package forward

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
)

const (
	maxMessage = 1 << 20 // Knot's messages have about 200 bytes
	// inbox is how many events of a connection can wait for an answer of Knot.
	inbox = 1024
	// holdLimit is how long an event waits for the latest list of pages.
	holdLimit = 5 * time.Second
)

// Kinds of changes that Knot sends. Events of other kinds are ignored. The
// value tells whether the change can make a page visible to a member.
var kinds = map[string]bool{
	"content": false, "created": true, "renamed": false, "moved": true,
	"archived": false, "restored": true, "purged": false,
}

type received struct {
	raw  []byte
	page uuid.UUID
	kind string
	at   time.Time
}

// ServeHTTP accepts a connection of Knot. Each of its pods opens one.
func (f *Forwarder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	got, want := sha256.Sum256([]byte(token)), sha256.Sum256([]byte(f.HookToken))
	if !found || f.HookToken == "" || subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
		http.Error(w, "the token is missing or wrong", http.StatusUnauthorized)
		return
	}
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		http.Error(w, "shutting down", http.StatusServiceUnavailable)
		return
	}
	f.knots.Add(1)
	f.mu.Unlock()
	defer f.knots.Done()

	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return // Accept has answered
	}
	defer func() { _ = conn.CloseNow() }()
	conn.SetReadLimit(maxMessage)
	f.Log.Info("Knot connected")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-f.closing:
			stopClosing := time.AfterFunc(time.Second, cancel)
			defer stopClosing.Stop()
			_ = conn.Close(websocket.StatusGoingAway, "")
			cancel()
		case <-ctx.Done():
		}
	}()

	// Reading goes on while events wait, because it also answers pings.
	events := make(chan received, inbox)
	go func() {
		defer close(events)
		for {
			_, raw, err := conn.Read(ctx)
			if err != nil {
				return
			}
			if e, ok := parse(raw); ok {
				e.at = f.Now()
				events <- e
			}
		}
	}()
	select {
	case <-f.ready:
	case <-f.closing:
	}
	for e := range events {
		f.forward(ctx, e)
	}
	f.Log.Info("Knot disconnected")
}

func parse(raw []byte) (e received, ok bool) {
	var msg struct {
		Type string    `json:"type"`
		Page uuid.UUID `json:"doc_id"`
		Kind string    `json:"kind"`
	}
	if json.Unmarshal(raw, &msg) != nil || msg.Type != "page_changed" {
		return e, false
	}
	_, known := kinds[msg.Kind]
	return received{raw: raw, page: msg.Page, kind: msg.Kind}, known
}

// forward hands an event to each matching target once.
func (f *Forwarder) forward(ctx context.Context, e received) {
	routes := f.routes.Load()
	subs := routes.byPage[e.page]
	if kinds[e.kind] {
		var stale []*access
		for _, s := range subs {
			if a := routes.access[s.User]; a != nil {
				stale = append(stale, a)
			}
		}
		// While Knot does not answer, the last list must do.
		limited, cancel := context.WithTimeout(ctx, holdLimit)
		f.refresh(limited, stale, e.at)
		cancel()
	}
	now := f.Now()
	sinks := map[*running][]uuid.UUID{}
	for _, s := range subs {
		a, t := routes.access[s.User], routes.target[s.Sink]
		if a != nil && t != nil && a.sees(e.page, now) && !slices.Contains(sinks[t], s.Sink) {
			sinks[t] = append(sinks[t], s.Sink)
		}
	}
	for t, ids := range sinks {
		t.deliver(delivery{e.raw, ids})
	}
}
