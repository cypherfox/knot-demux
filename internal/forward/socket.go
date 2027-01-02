package forward

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/cypherfox/knot-demux/internal/receiver"
)

// These follow Knot, so that receivers see no difference.
const (
	connectTimeout = 10 * time.Second
	sendTimeout    = 10 * time.Second
	pingEvery      = 30 * time.Second
	backoffMin     = 500 * time.Millisecond
	backoffMax     = 30 * time.Second
	queueLength    = 4096
)

var (
	errClosed     = errors.New("the receiver closed the connection")
	errNoPong     = errors.New("the receiver stopped answering")
	errNotTaken   = errors.New("the receiver did not accept an event in time")
	errStopped    = errors.New("stopped")
	errRefused    = errors.New("cannot connect to the receiver")
	errTimeout    = errors.New("the receiver did not answer in time")
	errBadTLSCert = errors.New("the certificate of the receiver is not valid")
)

// socket speaks Knot's own protocol.
type socket struct {
	target   Target
	observer observer
	hello    []byte
	client   *http.Client
	draining chan struct{}
	drainOne sync.Once

	// queue belongs to the open connection, or is nil. Each connection gets a
	// new one, so that events are never sent late.
	queueing sync.Mutex
	queue    chan delivery
	state    atomic.Pointer[bool]
}

func newSocket(f *Forwarder, target Target, o observer) deliverer {
	version := "unknown"
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		version = info.Main.Version
	}
	hello, _ := json.Marshal(map[string]string{
		"type": "hello", "instance_id": f.replica.String(), "version": version,
	})
	s := &socket{target: target, observer: o, hello: hello, draining: make(chan struct{})}
	scheme := "wss"
	if u, err := url.Parse(target.URL); err == nil {
		scheme = u.Scheme
	}
	s.client = &http.Client{
		// There is no proxy, because it would circumvent the address rules.
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, address string) (net.Conn, error) {
				return f.Receivers.Dial(ctx, scheme, address)
			},
			TLSClientConfig:   &tls.Config{RootCAs: f.CAs, MinVersion: tls.VersionTLS12},
			DisableKeepAlives: true,
		},
		// The token must not go elsewhere.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return s
}

func (s *socket) connected() *bool { return s.state.Load() }

func (s *socket) drain() { s.drainOne.Do(func() { close(s.draining) }) }

func (s *socket) deliver(d delivery) {
	s.queueing.Lock()
	defer s.queueing.Unlock()
	if s.queue == nil {
		s.observer.dropped(notConnected, 1)
		return
	}
	select {
	case s.queue <- d:
	default: // the receiver is too slow
		s.observer.dropped(queueFull, 1)
	}
}

func (s *socket) setQueue(queue chan delivery) {
	s.queueing.Lock()
	defer s.queueing.Unlock()
	s.queue = queue
}

func (s *socket) setState(connected bool, problem string) {
	s.state.Store(&connected)
	s.observer.state(connected, problem)
}

func (s *socket) run(ctx context.Context) {
	delay := backoffMin
	for {
		conn, err := s.connect(ctx)
		if err == nil {
			delay = backoffMin
			err = s.session(ctx, conn)
		}
		if ctx.Err() != nil || errors.Is(err, errStopped) {
			return
		}
		s.setState(false, err.Error())
		select {
		case <-ctx.Done():
			return
		case <-s.draining:
			return
		case <-time.After(delay/2 + rand.N(delay/2)):
		}
		delay = min(2*delay, backoffMax)
	}
}

// connect returns an error that may be shown to users.
func (s *socket) connect(ctx context.Context) (*websocket.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	go func() {
		select {
		case <-s.draining: // nothing is waiting for this connection
			cancel()
		case <-ctx.Done():
		}
	}()
	header := http.Header{}
	if s.target.Token != "" {
		header.Set("Authorization", "Bearer "+s.target.Token)
	}
	conn, res, err := websocket.Dial(ctx, s.target.URL, &websocket.DialOptions{HTTPClient: s.client, HTTPHeader: header})
	if err == nil {
		return conn, nil
	}
	var badCert *tls.CertificateVerificationError
	var badHost x509.HostnameError
	var network net.Error
	switch {
	case res != nil:
		return nil, fmt.Errorf("the receiver answered with status %d instead of opening a WebSocket", res.StatusCode)
	case errors.Is(err, receiver.ErrAddress):
		return nil, receiver.ErrAddress
	case errors.As(err, &badCert), errors.As(err, &badHost):
		return nil, errBadTLSCert
	case ctx.Err() != nil, errors.As(err, &network) && network.Timeout():
		return nil, errTimeout
	}
	return nil, errRefused
}

// session delivers events until the connection ends. It returns the reason.
func (s *socket) session(parent context.Context, conn *websocket.Conn) error {
	ctx, end := context.WithCancelCause(parent)
	var helpers sync.WaitGroup
	defer func() {
		end(nil)
		_ = conn.CloseNow()
		helpers.Wait()
	}()
	helpers.Go(func() { end(discard(ctx, conn)) })
	helpers.Go(func() { end(ping(ctx, conn, pingEvery)) })

	if !send(ctx, conn, s.hello) {
		return causeOr(ctx, errNotTaken)
	}
	queue := make(chan delivery, queueLength)
	s.setQueue(queue)
	lost := 0 // whether the event being sent was lost
	defer func() {
		s.setQueue(nil)
		s.observer.dropped(connectionLost, lost+len(queue))
	}()
	s.setState(true, "")
	for {
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case d := <-queue:
			if !send(ctx, conn, d.event) {
				lost = 1
				return causeOr(ctx, errNotTaken)
			}
			s.observer.delivered(d.sinks)
		case <-s.draining:
			for len(queue) > 0 {
				d := <-queue
				if !send(ctx, conn, d.event) {
					lost = 1
					return errStopped
				}
				s.observer.delivered(d.sinks)
			}
			hurry := time.AfterFunc(time.Second, func() { _ = conn.CloseNow() })
			defer hurry.Stop()
			_ = conn.Close(websocket.StatusGoingAway, "")
			return errStopped
		}
	}
}

// causeOr prefers the reason why ctx has ended.
func causeOr(ctx context.Context, otherwise error) error {
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	return otherwise
}

func send(ctx context.Context, conn *websocket.Conn, msg []byte) bool {
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	return conn.Write(ctx, websocket.MessageText, msg) == nil
}

// discard ignores what the receiver sends. Reading also handles pongs.
func discard(ctx context.Context, conn *websocket.Conn) error {
	conn.SetReadLimit(-1)
	for {
		_, r, err := conn.Reader(ctx)
		if err == nil {
			_, err = io.Copy(io.Discard, r)
		}
		if err != nil {
			return errClosed
		}
	}
}

// ping returns when two pings in a row are unanswered.
func ping(ctx context.Context, conn *websocket.Conn, every time.Duration) error {
	for missed := 0; ; {
		if missed == 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(every):
			}
		}
		limited, cancel := context.WithTimeout(ctx, every)
		err := conn.Ping(limited)
		cancel()
		if err == nil {
			missed = 0
			continue
		}
		if missed++; missed == 2 || ctx.Err() != nil {
			return errNoPong
		}
	}
}
