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

// kinds are the changes that Knot sends. Events of other kinds are ignored.
var kinds = map[string]struct {
	appears bool // it can make a page visible to a member, or put it elsewhere
	leaves  bool // it matters where the page was before, see Store.Recall
}{
	"content":  {},
	"created":  {appears: true},
	"renamed":  {},
	"moved":    {appears: true, leaves: true},
	"archived": {leaves: true},
	"restored": {appears: true, leaves: true},
	"purged":   {leaves: true},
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
	f.count.knots.Inc()
	defer f.count.knots.Dec()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// What has arrived is handled even after the connection has ended.
	handling, giveUp := context.WithCancel(context.Background())
	defer giveUp()
	go func() {
		select {
		case <-f.closing:
			time.AfterFunc(drainLimit, giveUp)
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
				f.count.received.WithLabelValues(e.kind).Inc()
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
		f.forward(ctx, handling, e)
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

// forward hands an event to each matching target once. Knot is asked only while
// it is connected.
func (f *Forwarder) forward(connected, handling context.Context, e received) {
	routes, kind := f.routes.Load(), kinds[e.kind]
	if kind.appears {
		var stale []*access
		for user, byPage := range routes.byUser {
			if a := routes.access[user]; a != nil && mayCover(byPage, e.page) {
				stale = append(stale, a)
			}
		}
		// While Knot does not answer, the last list must do.
		limited, cancel := context.WithTimeout(connected, holdLimit)
		f.refresh(limited, stale, e.at)
		cancel()
	}
	now := f.Now()
	var subs []Subscription
	for user, byPage := range routes.byUser {
		if a := routes.access[user]; a != nil {
			subs = append(subs, covering(byPage, a.path(e.page, now))...)
		}
	}
	if kind.leaves {
		limited, cancel := context.WithTimeout(handling, holdLimit)
		followers, err := f.Store.Recall(limited, e.kind, e.page, now, now.Add(-justLeft))
		cancel()
		if err != nil {
			f.Log.Error("cannot look up where a page was", "kind", e.kind, "error", err)
		}
		for _, who := range followers {
			if a := routes.access[who.UserID]; a == nil || !a.works(now) {
				continue
			}
			for _, s := range routes.byUser[who.UserID][who.RootID] {
				if s.Subtree || s.Page == e.page {
					subs = append(subs, s)
				}
			}
		}
	}
	sinks := map[*running][]uuid.UUID{}
	for _, s := range subs {
		// The target is nil if the sink cannot be used.
		if t := routes.target[s.Sink]; !slices.Contains(sinks[t], s.Sink) {
			sinks[t] = append(sinks[t], s.Sink)
		}
	}
	for t, ids := range sinks {
		if t == nil {
			f.count.dropped.WithLabelValues(notConnected).Add(float64(len(ids)))
			continue
		}
		t.deliver(delivery{e.raw, ids})
	}
}

// mayCover tells whether the page is followed, or could be below one that is.
func mayCover(byPage map[uuid.UUID][]Subscription, page uuid.UUID) bool {
	if len(byPage[page]) > 0 {
		return true
	}
	for _, subs := range byPage {
		if slices.ContainsFunc(subs, func(s Subscription) bool { return s.Subtree }) {
			return true
		}
	}
	return false
}
