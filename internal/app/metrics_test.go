package app_test

import (
	"fmt"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/cypherfox/knot-demux/internal/app"
)

func freeAddress(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	return ln.Addr().String()
}

func wantMetrics(t *testing.T, address string, lines ...string) {
	t.Helper()
	eventually(t, func() string {
		_, body := get(t, "http://"+address+"/metrics")
		for _, line := range lines {
			if !strings.Contains(body, "\n"+line+"\n") {
				return fmt.Sprintf("no %q in:\n%s", line, body)
			}
		}
		return ""
	})
}

func TestMetrics(t *testing.T) {
	t.Parallel()
	address := freeAddress(t)
	d := startWithLogin(t, func(c *app.Config) {
		allowLoopback(c)
		c.MetricsAddr = address
	})
	wantMetrics := func(lines ...string) {
		t.Helper()
		wantMetrics(t, address, lines...)
	}
	// Alerts need the series before anything happens.
	wantMetrics("demux_knot_connections 0", `demux_targets{state="connected"} 0`, `demux_targets{state="disconnected"} 0`,
		`demux_events_received_total{kind="content"} 0`, "demux_events_forwarded_total 0",
		`demux_events_dropped_total{reason="not_connected"} 0`, `demux_events_dropped_total{reason="queue_full"} 0`,
		`demux_events_dropped_total{reason="connection_lost"} 0`)

	d.showPages()
	alice := d.logInAs("alice")
	alice.useKey(aliceKey)
	docs := alice.createTenant("Secret project")
	r := newReceiver(t)
	alice.follow(docs, r.url, "", handbook, guide)
	alice.follow(docs, r.url, "", handbook) // the same target
	down := alice.addSink(docs, `{"name": "down", "type": "knot-websocket", "url": "ws://127.0.0.1:1/"}`)
	alice.call(200, "PATCH", "/tenants/"+docs.ID+"/sinks/"+down.ID+"/subscriptions", set(guide, false))
	wantMetrics(`demux_targets{state="connected"} 1`, `demux_targets{state="disconnected"} 1`)
	conn, _ := upstream(t, d.url, hookToken)
	other, _ := upstream(t, d.url, hookToken)
	wantMetrics("demux_knot_connections 2")
	_ = other.CloseNow()

	send(t, conn, event(handbook, "content", "1"), event(handbook, "renamed", "2"), event(guide, "content", "3"),
		event(plan, "content", "4"), event(handbook, "painted", "5"))
	r.want(event(handbook, "content", "1"), event(handbook, "renamed", "2"), event(guide, "content", "3"))
	wantMetrics("demux_knot_connections 1", `demux_events_received_total{kind="content"} 3`,
		`demux_events_received_total{kind="renamed"} 1`, "demux_events_forwarded_total 3",
		`demux_events_dropped_total{reason="not_connected"} 1`)

	_, body := get(t, "http://"+address+"/metrics")
	for _, secret := range []string{"127.0.0.1", "Secret", "alice", docs.ID, handbook} {
		if strings.Contains(body, secret) {
			t.Errorf("the metrics contain %q", secret)
		}
	}
	// The public port does not serve them.
	if res, body := get(t, d.url+"/metrics"); strings.Contains(body, "demux_") {
		t.Errorf("GET /metrics on the public port = %d %s", res.StatusCode, body)
	}
	if res, _ := get(t, "http://"+address+"/api/session"); res.StatusCode != http.StatusNotFound {
		t.Errorf("the metrics port serves the API: %d", res.StatusCode)
	}
}

func TestMetricsCountEventsThatAStalledReceiverMisses(t *testing.T) {
	t.Parallel()
	address := freeAddress(t)
	d := startWithLogin(t, func(c *app.Config) {
		allowLoopback(c)
		c.MetricsAddr = address
	})
	d.showPages()
	alice := d.logInAs("alice")
	alice.useKey(aliceKey)
	docs := alice.createTenant("docs")
	stalled, healthy := newReceiver(t), newReceiver(t)
	stalled.mute.Store(true)
	sink := alice.follow(docs, stalled.url, "", handbook)
	alice.follow(docs, healthy.url, "", area)
	conn, _ := upstream(t, d.url, hookToken)
	d.settle(conn, healthy, area)

	// More than the connection and the queue hold.
	const sent = 7000
	pad := strings.Repeat("x", 8_000)
	for range sent {
		send(t, conn, event(handbook, "content", pad))
	}
	var before, full, lost, forwarded int
	read := func() {
		_, body := get(t, "http://"+address+"/metrics")
		for name, n := range map[string]*int{
			"demux_events_forwarded_total ": &forwarded, `demux_events_dropped_total{reason="queue_full"} `: &full,
			`demux_events_dropped_total{reason="connection_lost"} `: &lost,
		} {
			_, rest, _ := strings.Cut(body, "\n"+name)
			if _, err := fmt.Sscan(rest, n); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
	}
	d.settle(conn, healthy, area)
	if read(); full == 0 || lost != 0 {
		t.Errorf("%d events found the queue full and %d were lost, want some and none", full, lost)
	}
	before = forwarded
	// What is still in the queue is lost with the sink.
	alice.call(204, "DELETE", "/tenants/"+docs.ID+"/sinks/"+sink, "")
	eventually(t, func() string {
		if read(); lost < 4096 {
			return fmt.Sprintf("%d events were lost", lost)
		}
		return ""
	})
	// Every event counts once. The healthy receiver has got the others.
	if others := len(healthy.events()); full+lost+forwarded-others > sent+before || full+lost > sent {
		t.Errorf("of %d events, %d found the queue full and %d were lost", sent, full, lost)
	}
}
