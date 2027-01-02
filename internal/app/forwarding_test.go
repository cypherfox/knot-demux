package app_test

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/cypherfox/knot-demux/internal/app"
	"github.com/cypherfox/knot-demux/internal/receiver"
	"github.com/cypherfox/knot-demux/internal/testknot"
	"github.com/cypherfox/knot-demux/internal/version"
)

const hookToken = "hook-token-of-knot"

// wsReceiver is a receiver of page events, as tenants run them.
type wsReceiver struct {
	t    *testing.T
	url  string
	mute atomic.Bool // stops reading, also pings

	mu      sync.Mutex
	conns   []*websocket.Conn
	headers []http.Header
	got     []string
}

func newReceiver(t *testing.T) *wsReceiver { return startReceiver(t, httptest.NewServer) }

func startReceiver(t *testing.T, start func(http.Handler) *httptest.Server) *wsReceiver {
	t.Helper()
	r := &wsReceiver{t: t}
	srv := start(r)
	r.url = "ws" + strings.TrimPrefix(srv.URL, "http") + "/events"
	t.Cleanup(func() {
		r.hangUp()
		srv.Close()
	})
	return r
}

func (r *wsReceiver) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	conn, err := websocket.Accept(w, req, nil)
	if err != nil {
		return
	}
	conn.SetReadLimit(1 << 20)
	r.mu.Lock()
	r.conns = append(r.conns, conn)
	r.headers = append(r.headers, req.Header)
	r.mu.Unlock()
	if r.mute.Load() {
		return // the connection stays open
	}
	for {
		_, msg, err := conn.Read(context.Background())
		if err != nil {
			return
		}
		r.mu.Lock()
		r.got = append(r.got, string(msg))
		r.mu.Unlock()
	}
}

// hangUp closes all connections.
func (r *wsReceiver) hangUp() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, c := range r.conns {
		_ = c.CloseNow()
	}
}

func (r *wsReceiver) connections() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.conns)
}

// events returns what has arrived, without the greetings.
func (r *wsReceiver) events() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(r.got), func(m string) bool { return strings.Contains(m, `"hello"`) })
}

func (r *wsReceiver) want(events ...string) {
	r.t.Helper()
	eventually(r.t, func() string {
		if got := r.events(); !slices.Equal(got, events) {
			return fmt.Sprintf("received %.300q, want %.300q", got, events)
		}
		return ""
	})
}

// eventually waits until check returns no complaint.
func eventually(t *testing.T, check func() string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		complaint := check()
		if complaint == "" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal(complaint)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// upstream connects to demux as a pod of Knot does.
func upstream(t *testing.T, demuxURL, token string) (*websocket.Conn, int) {
	t.Helper()
	header := http.Header{}
	if token != "" {
		header.Set("Authorization", "Bearer "+token)
	}
	conn, res, err := websocket.Dial(t.Context(), demuxURL+"/knot/events", &websocket.DialOptions{HTTPHeader: header})
	if err != nil {
		if res == nil {
			t.Fatal(err)
		}
		return nil, res.StatusCode
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	send(t, conn, `{"type":"hello","instance_id":"3f0c1a52-8d4e-4f6b-9a77-2b1c5e0d9a10","version":"0.15.0"}`)
	return conn, res.StatusCode
}

func send(t *testing.T, conn *websocket.Conn, messages ...string) {
	t.Helper()
	for _, m := range messages {
		if err := conn.Write(t.Context(), websocket.MessageText, []byte(m)); err != nil {
			t.Fatal(err)
		}
	}
}

// event has a field that demux does not know, and spaces, to show that it is
// passed on as it is.
func event(page, kind, note string) string {
	return fmt.Sprintf(`{"type":"page_changed", "doc_id":%q,"workspace_id":"7e2a9f10-0000-4000-8000-000000000000","kind":%q,"at":"2026-11-22T10:00:01.234Z","note":%q}`, page, kind, note)
}

type status struct {
	State          string
	LastError      string     `json:"last_error"`
	LastErrorAt    *time.Time `json:"last_error_at"`
	LastDeliveryAt *time.Time `json:"last_delivery_at"`
}

func (p *person) status(tn tenant, sink string) status {
	p.d.t.Helper()
	return decode[struct{ Status status }](p.d.t, p.call(200, "GET", "/tenants/"+tn.ID+"/sinks/"+sink, "")).Status
}

func (p *person) wantState(tn tenant, sink, state string) status {
	p.d.t.Helper()
	var got status
	eventually(p.d.t, func() string {
		if got = p.status(tn, sink); got.State != state {
			return fmt.Sprintf("status = %+v, want %s", got, state)
		}
		return ""
	})
	return got
}

// follow adds a sink for a receiver, lets it follow pages and waits until demux
// is connected.
func (p *person) follow(tn tenant, url, token string, pages ...string) string {
	p.d.t.Helper()
	id := p.addSink(tn, fmt.Sprintf(`{"name": "x", "type": "knot-websocket", "url": %q, "token": %q}`, url, token)).ID
	for _, page := range pages {
		p.call(200, "PATCH", "/tenants/"+tn.ID+"/sinks/"+id+"/subscriptions", set(page, false))
	}
	p.wantState(tn, id, "connected")
	return id
}

// connectLocally keeps tests from connecting to real hosts.
func connectLocally(ctx context.Context, hostPort string) (net.Conn, error) {
	if !strings.HasPrefix(hostPort, "127.") {
		return nil, errors.New("not in tests")
	}
	return new(net.Dialer).DialContext(ctx, "tcp", hostPort)
}

func allowLoopback(c *app.Config) {
	c.AllowedReceivers, _ = receiver.ParseExceptions("127.0.0.0/8")
}

// startForwarding has alice and bob with their keys, and a tenant of alice.
func startForwarding(t *testing.T) (d *demux, alice, bob *person, docs tenant) {
	t.Helper()
	d = startWithLogin(t, allowLoopback)
	d.showPages()
	alice, bob = d.logInAs("alice"), d.logInAs("bob")
	alice.useKey(aliceKey)
	bob.useKey(bobKey)
	return d, alice, bob, alice.createTenant("docs")
}

// settle waits until an event for the page arrives at the receiver, which
// shows that demux has read the latest routes. Others must have been sent
// before.
func (d *demux) settle(conn *websocket.Conn, r *wsReceiver, page string) {
	d.t.Helper()
	n := 0
	eventually(d.t, func() string {
		n++
		note := fmt.Sprintf("settle %d", n)
		send(d.t, conn, event(page, "content", note))
		time.Sleep(50 * time.Millisecond)
		if !slices.ContainsFunc(r.events(), func(e string) bool { return strings.Contains(e, note) }) {
			return "events for " + page + " do not arrive"
		}
		return ""
	})
	r.mu.Lock()
	r.got = nil
	r.mu.Unlock()
}

func TestOnlyKnotCanSendEvents(t *testing.T) {
	t.Parallel()
	d := startWithLogin(t, nil)
	for token, want := range map[string]int{"": 401, "wrong": 401, hookToken + "x": 401, hookToken: 101} {
		if _, got := upstream(t, d.url, token); got != want {
			t.Errorf("token %q: status %d, want %d", token, got, want)
		}
	}
	// A server without a token refuses everybody.
	d = startWithLogin(t, func(c *app.Config) { c.HookToken = "" })
	if _, got := upstream(t, d.url, ""); got != 401 {
		t.Errorf("no token configured: status %d, want 401", got)
	}
}

func TestEventsAreForwardedUnchanged(t *testing.T) {
	t.Parallel()
	d, alice, _, docs := startForwarding(t)
	r := newReceiver(t)
	id := alice.follow(docs, r.url, "s3cret", handbook, area)
	if got := alice.status(docs, id); got.LastDeliveryAt != nil || got.LastError != "" {
		t.Errorf("status before the first event = %+v", got)
	}
	conn, _ := upstream(t, d.url, hookToken)
	d.settle(conn, r, area)
	var want []string
	for _, kind := range []string{"content", "created", "renamed", "moved", "archived", "restored", "purged"} {
		want = append(want, event(handbook, kind, "é"))
	}
	send(t, conn, `{"type":"news"}`, `no JSON`, event(handbook, "unknown", ""), event(guide, "content", ""), event("x", "content", ""))
	send(t, conn, want...)
	r.want(want...)

	r.mu.Lock()
	hello := struct {
		Type, Version string
		InstanceID    string `json:"instance_id"`
	}{}
	auth := r.headers[0].Get("Authorization")
	r.mu.Unlock()
	if auth != "Bearer s3cret" {
		t.Errorf("Authorization = %q", auth)
	}
	// The greeting was dropped by settle, so look at a new connection.
	r.hangUp()
	eventually(t, func() string {
		r.mu.Lock()
		defer r.mu.Unlock()
		for _, m := range r.got {
			if err := json.Unmarshal([]byte(m), &hello); err == nil && hello.Type == "hello" && hello.InstanceID != "" && hello.Version == version.Current {
				return ""
			}
		}
		return fmt.Sprintf("no greeting of version %s, last %+v", version.Current, hello)
	})
	eventually(t, func() string {
		if got := alice.status(docs, id); got.State != "connected" || got.LastDeliveryAt == nil || got.LastError == "" {
			return fmt.Sprintf("status = %+v, want a delivery and the lost connection", got)
		}
		return ""
	})
}

func TestOneDeliveryPerURLAndToken(t *testing.T) {
	t.Parallel()
	d, alice, bob, docs := startForwarding(t)
	other := bob.createTenant("other")
	r, separate := newReceiver(t), newReceiver(t)
	first := alice.follow(docs, r.url, "a", handbook)
	alice.follow(docs, r.url, "a", handbook, area)
	shared := bob.follow(other, r.url, "a", handbook)
	idle := bob.follow(other, r.url, "a", guide)
	bob.follow(other, separate.url, "b", handbook)
	if n := r.connections(); n != 1 {
		t.Errorf("%d connections to the shared target, want 1", n)
	}
	conn, _ := upstream(t, d.url, hookToken)
	d.settle(conn, r, area) // area reaches only alice's second sink
	send(t, conn, event(handbook, "content", "1"))
	r.want(event(handbook, "content", "1"))
	separate.want(event(handbook, "content", "1"))

	for who, sink := range map[*person]string{alice: first, bob: shared} {
		tn := docs
		if who == bob {
			tn = other
		}
		eventually(t, func() string {
			if who.status(tn, sink).LastDeliveryAt == nil {
				return "a sink shows no delivery"
			}
			return ""
		})
	}
	// Bob must not learn that others use the same receiver.
	if got := bob.status(other, idle); got.LastDeliveryAt != nil {
		t.Errorf("a sink shows a delivery that it did not cause: %+v", got)
	}

	// Another token is another target.
	bob.follow(other, r.url, "z", handbook)
	send(t, conn, event(handbook, "content", "2"))
	r.want(event(handbook, "content", "1"), event(handbook, "content", "2"), event(handbook, "content", "2"))
}

func TestPagesThatTheMemberCannotSeeAreNotForwarded(t *testing.T) {
	t.Parallel()
	d, alice, bob, docs := startForwarding(t)
	r := newReceiver(t)
	bob.join(alice, docs)
	id := alice.follow(docs, r.url, "", handbook, guide, area)
	conn, _ := upstream(t, d.url, hookToken)
	d.settle(conn, r, area)

	// Access to the area ends in Knot, which sends no event for that.
	d.knot.Show(aliceKey, testknot.Page{ID: handbook, Title: "Handbook"}, testknot.Page{ID: guide, Title: "Guide"})
	d.ahead.Add(int64(6 * time.Minute))
	d.wantStops(conn, r, area, handbook)

	// A page that comes back from the archive is checked at once.
	d.showPages()
	send(t, conn, event(area, "restored", ""))
	r.want(event(area, "restored", ""))

	// A rejected key ends everything that depends on it, but not bob's part.
	bob.call(200, "PATCH", "/tenants/"+docs.ID+"/sinks/"+id+"/subscriptions", set(guide, false))
	d.settle(conn, r, guide)
	d.knot.Revoke(aliceKey)
	d.ahead.Add(int64(6 * time.Minute))
	d.wantStops(conn, r, handbook, guide)
	d.wantStops(conn, r, area, guide)

	// So does leaving the tenant.
	alice.call(204, "DELETE", "/tenants/"+docs.ID+"/members/"+bob.User.ID, "")
	r.wantSilence(conn, guide)
}

// wantStops waits until events for one page stop, while those for another go on.
func (d *demux) wantStops(conn *websocket.Conn, r *wsReceiver, stopped, running string) {
	d.t.Helper()
	n := 0
	eventually(d.t, func() string {
		n++
		note := fmt.Sprintf("stop %d", n)
		send(d.t, conn, event(stopped, "content", note), event(running, "content", note))
		eventually(d.t, func() string {
			if !slices.Contains(r.events(), event(running, "content", note)) {
				return "events for " + running + " stopped too"
			}
			return ""
		})
		if slices.Contains(r.events(), event(stopped, "content", note)) {
			return "events for " + stopped + " still arrive"
		}
		return ""
	})
	r.mu.Lock()
	r.got = nil
	r.mu.Unlock()
}

// wantSilence waits until events for a page stop.
func (r *wsReceiver) wantSilence(conn *websocket.Conn, page string) {
	r.t.Helper()
	eventually(r.t, func() string {
		before := len(r.events())
		send(r.t, conn, event(page, "content", "silence"))
		time.Sleep(200 * time.Millisecond)
		if len(r.events()) > before {
			return "events for " + page + " still arrive"
		}
		return ""
	})
}

func TestForwardingStopsAnHourAfterLosingKnot(t *testing.T) {
	t.Parallel()
	d, alice, _, docs := startForwarding(t)
	r := newReceiver(t)
	alice.follow(docs, r.url, "", handbook)
	conn, _ := upstream(t, d.url, hookToken)
	d.settle(conn, r, handbook)
	d.knot.SetDown(true)
	d.ahead.Add(int64(50 * time.Minute))
	time.Sleep(time.Second) // demux asks Knot again and fails
	d.settle(conn, r, handbook)
	d.ahead.Add(int64(11 * time.Minute))
	r.wantSilence(conn, handbook)
	d.knot.SetDown(false)
	d.ahead.Add(int64(time.Minute))
	d.settle(conn, r, handbook)
}

func TestAddressRulesApplyOnEveryConnection(t *testing.T) {
	t.Parallel()
	// The name is public when the sink is saved, and then leads to the receiver
	// on this machine.
	var lookups atomic.Int64
	var d *demux
	private := startReceiver(t, httptest.NewTLSServer)
	d = startWithLogin(t, func(c *app.Config) {
		c.LookupHost = func(context.Context, string) ([]netip.Addr, error) {
			if lookups.Add(1) == 1 {
				return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
			}
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		}
	})
	alice := d.logInAs("alice")
	docs := alice.createTenant("docs")
	url := strings.Replace(private.url, "127.0.0.1", "example.com", 1)
	id := alice.addSink(docs, fmt.Sprintf(`{"name": "x", "type": "knot-websocket", "url": %q}`, url)).ID
	if got := alice.wantState(docs, id, "disconnected"); got.LastError != "the host must have a public address" || got.LastErrorAt == nil {
		t.Errorf("status = %+v", got)
	}
	if private.connections() != 0 {
		t.Error("demux connected to a private address")
	}
}

func TestReceiversWithTLS(t *testing.T) {
	t.Parallel()
	var srv *httptest.Server
	r := startReceiver(t, func(h http.Handler) *httptest.Server { srv = httptest.NewTLSServer(h); return srv })
	d := startWithLogin(t, func(c *app.Config) {
		allowLoopback(c)
		c.LookupHost = func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		}
		c.ReceiverCAs = x509.NewCertPool()
		c.ReceiverCAs.AddCert(srv.Certificate())
	})
	alice := d.logInAs("alice")
	docs := alice.createTenant("docs")
	// The certificate is for example.com.
	alice.follow(docs, strings.Replace(r.url, "127.0.0.1", "example.com", 1), "")
	wrong := alice.addSink(docs, fmt.Sprintf(`{"name": "x", "type": "knot-websocket", "url": %q}`, strings.Replace(r.url, "127.0.0.1", "other.example.net", 1))).ID
	if got := alice.wantState(docs, wrong, "disconnected"); !strings.Contains(got.LastError, "certificate") {
		t.Errorf("status = %+v", got)
	}
}

func TestProblemsOfReceiversAreShown(t *testing.T) {
	t.Parallel()
	d, alice, _, docs := startForwarding(t)
	var leaked atomic.Bool
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { leaked.Store(true) }))
	defer elsewhere.Close()
	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, elsewhere.URL, http.StatusFound)
			return
		}
		http.Error(w, "internal secret", http.StatusUnauthorized)
	}))
	defer refusing.Close()
	base := strings.Replace(refusing.URL, "http", "ws", 1)
	for url, want := range map[string]string{
		base + "/":         "status 401",
		base + "/redirect": "status 302",
		"ws://127.0.0.1:1": "cannot connect",
	} {
		id := alice.addSink(docs, fmt.Sprintf(`{"name": "x", "type": "knot-websocket", "url": %q, "token": "t"}`, url)).ID
		if got := alice.wantState(docs, id, "disconnected"); !strings.Contains(got.LastError, want) || strings.Contains(got.LastError, "secret") {
			t.Errorf("%s: status = %+v, want %q", url, got, want)
		}
		// Moving the sink to a working receiver forgets the old problem.
		r := newReceiver(d.t)
		alice.call(200, "PATCH", "/tenants/"+docs.ID+"/sinks/"+id, fmt.Sprintf(`{"url": %q, "token": ""}`, r.url))
		if got := alice.wantState(docs, id, "connected"); got.LastError != "" {
			t.Errorf("after the change: %+v", got)
		}
	}
	if leaked.Load() {
		t.Error("demux followed a redirect with the token")
	}
}

func TestAStalledReceiverDoesNotDelayOthers(t *testing.T) {
	t.Parallel()
	d, alice, _, docs := startForwarding(t)
	stalled, healthy := newReceiver(t), newReceiver(t)
	stalled.mute.Store(true)
	alice.follow(docs, stalled.url, "", handbook)
	alice.follow(docs, healthy.url, "", handbook, area)
	conn, _ := upstream(t, d.url, hookToken)
	d.settle(conn, healthy, area)
	// More than the connection and the queue of the stalled receiver hold. In
	// portions, so that the healthy one keeps up.
	pad := strings.Repeat("x", 8_000)
	for i := range 7 {
		var want []string
		for j := range 1000 {
			want = append(want, event(handbook, "content", fmt.Sprint(i, j, pad)))
		}
		send(t, conn, want...)
		healthy.want(want...)
		healthy.mu.Lock()
		healthy.got = nil
		healthy.mu.Unlock()
	}
}

func TestReplicasShareTheWork(t *testing.T) {
	t.Parallel()
	d, alice, _, docs := startForwarding(t)
	second := serve(t, d.cfg, builtFrontend)
	r := newReceiver(t)
	id := alice.follow(docs, r.url, "", handbook)
	eventually(t, func() string {
		if n := r.connections(); n != 2 {
			return fmt.Sprintf("%d connections, want one per replica", n)
		}
		return ""
	})
	one, _ := upstream(t, d.url, hookToken)
	two, _ := upstream(t, second, hookToken)
	d.settle(one, r, handbook)
	d.settle(two, r, handbook)
	send(t, one, event(handbook, "content", "from one"))
	r.want(event(handbook, "content", "from one"))
	send(t, two, event(handbook, "content", "from two"))
	r.want(event(handbook, "content", "from one"), event(handbook, "content", "from two"))

	// Changes made at the first replica reach the second.
	path := "/tenants/" + docs.ID + "/sinks/" + id
	alice.call(200, "PATCH", path+"/subscriptions", set(guide, false))
	d.settle(two, r, guide)
	alice.call(200, "PATCH", path+"/subscriptions", remove(handbook))
	d.wantStops(two, r, handbook, guide)
	other := newReceiver(t)
	alice.call(200, "PATCH", path, fmt.Sprintf(`{"url": %q}`, other.url))
	d.settle(two, other, guide)
	r.wantSilence(two, guide)
	r.mu.Lock()
	r.got = nil
	r.mu.Unlock()
	send(t, two, event(guide, "content", "after"))
	eventually(t, func() string {
		if !slices.Contains(other.events(), event(guide, "content", "after")) {
			return "the new URL receives nothing"
		}
		return ""
	})
	if got := r.events(); len(got) != 0 {
		t.Errorf("the old URL still receives %q", got)
	}
	alice.call(204, "DELETE", path, "")
	other.wantSilence(two, guide)
}

// A receiver that never answers has nothing to lose, so it must not delay a
// deploy.
func TestShutdownDoesNotWaitForUnansweredConnections(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	d := startWithLogin(t, allowLoopback)
	alice := d.logInAs("alice")
	cfg := d.cfg
	ctx, stop := context.WithCancel(t.Context())
	srv, err := app.New(ctx, cfg, builtFrontend, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx) }()
	alice.addSink(alice.createTenant("docs"), fmt.Sprintf(`{"name": "x", "type": "knot-websocket", "url": "ws://%s/"}`, ln.Addr()))
	for range 2 { // one connection per replica
		if _, err := ln.Accept(); err != nil {
			t.Fatal(err)
		}
	}
	began := time.Now()
	stop()
	if err := <-done; err != nil {
		t.Error(err)
	}
	if took := time.Since(began); took > 2*time.Second {
		t.Errorf("shutting down took %v", took)
	}
}

// What has arrived from Knot is delivered before demux stops.
func TestShutdownDeliversWhatHasArrived(t *testing.T) {
	t.Parallel()
	d, alice, _, docs := startForwarding(t)
	r := newReceiver(t)
	alice.follow(docs, r.url, "", handbook)
	ctx, stop := context.WithCancel(t.Context())
	srv, err := app.New(ctx, d.cfg, builtFrontend, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx) }()
	conn, _ := upstream(t, "http://"+srv.Addr(), hookToken)
	d.settle(conn, r, handbook)
	var want []string
	for i := range 300 {
		want = append(want, event(handbook, "content", fmt.Sprint(i)))
	}
	send(t, conn, want...)
	// Closing like Knot does ends the connection only after everything is read.
	_ = conn.Close(websocket.StatusNormalClosure, "")
	stop()
	if err := <-done; err != nil {
		t.Error(err)
	}
	r.want(want...)
}

func TestStatusIsHiddenFromOtherTenants(t *testing.T) {
	t.Parallel()
	d, alice, bob, docs := startForwarding(t)
	r := newReceiver(t)
	id := alice.follow(docs, r.url, "", handbook)
	bob.call(404, "GET", "/tenants/"+docs.ID+"/sinks/"+id, "")
	if n := d.count("SELECT count(*) FROM replicas"); n != 1 {
		t.Errorf("%d replicas, want 1", n)
	}
}
