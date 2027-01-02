package forward

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"

	"github.com/cypherfox/knot-demux/internal/receiver"
)

// A receiver whose machine is gone does not close its connection.
func TestPingNoticesReceiversThatStopAnswering(t *testing.T) {
	const every = 50 * time.Millisecond
	for name, answers := range map[string]bool{"answering": true, "silent": false} {
		t.Run(name, func(t *testing.T) {
			release := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer func() { _ = conn.CloseNow() }()
				if answers {
					_, _, _ = conn.Read(context.Background()) // answers pings
				}
				<-release
			}))
			defer srv.Close()
			defer close(release)
			conn, _, err := websocket.Dial(t.Context(), srv.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.CloseNow() }()
			ctx, cancel := context.WithTimeout(t.Context(), 10*every)
			defer cancel()
			go func() { _ = discard(ctx, conn) }()
			err = ping(ctx, conn, every)
			if noticed := ctx.Err() == nil && errors.Is(err, errNoPong); noticed == answers {
				t.Errorf("ping ended with %v", err)
			}
		})
	}
}

func TestEventsThatAStalledReceiverMissesAreCounted(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()
		<-release // without reading
	}))
	defer srv.Close()
	defer close(release)
	allowed, err := receiver.ParseExceptions("127.0.0.0/8")
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	dropped := map[string]int{}
	connected := make(chan struct{}, 1)
	f := New(Config{Receivers: receiver.Rules{Allowed: allowed, Lookup: receiver.LookupDNS}})
	s := newSocket(f, Target{URL: "ws" + srv.URL[len("http"):]}, observer{
		state: func(is bool, _ string) {
			if is {
				connected <- struct{}{}
			}
		},
		delivered: func([]uuid.UUID) { t.Error("an event counts as delivered") },
		dropped: func(reason string, events int) {
			mu.Lock()
			defer mu.Unlock()
			dropped[reason] += events
		},
	}).(*socket)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.run(ctx)
	}()
	<-connected

	// The first event is more than the connection holds, so sending it blocks.
	s.deliver(delivery{event: make([]byte, 64<<20)})
	for len(s.queue) > 0 {
		time.Sleep(time.Millisecond)
	}
	const tooMany = 100
	for range queueLength + tooMany {
		s.deliver(delivery{event: []byte("{}")})
	}
	mu.Lock()
	if dropped[queueFull] != tooMany || dropped[connectionLost] != 0 {
		t.Errorf("dropped %v, want %d because of the full queue", dropped, tooMany)
	}
	mu.Unlock()
	// The queue and the event being sent are lost with the connection.
	stop()
	<-done
	if dropped[queueFull] != tooMany || dropped[connectionLost] != queueLength+1 {
		t.Errorf("dropped %v, want also %d because of the lost connection", dropped, queueLength+1)
	}
}
