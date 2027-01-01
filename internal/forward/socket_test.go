package forward

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"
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
