package app_test

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/cypherfox/knot-demux/internal/app"
	"github.com/cypherfox/knot-demux/internal/testdb"
)

var key = []byte("0123456789abcdef0123456789abcdef")

var builtFrontend = fstest.MapFS{
	"index.html":           {Data: []byte("<title>knot-demux</title>")},
	"assets/app-abc123.js": {Data: []byte("console.log('app')")},
}

// start runs a whole server on a free port and returns its base URL.
func start(t *testing.T, dbURL string, assets fstest.MapFS) string {
	t.Helper()
	return serve(t, app.Config{Addr: "127.0.0.1:0", DatabaseURL: dbURL, EncryptionKey: key}, assets)
}

func serve(t *testing.T, cfg app.Config, assets fstest.MapFS) string {
	t.Helper()
	address, _ := serveUntil(t, cfg, assets)
	return address
}

// serveUntil also returns a function that stops the server before the test ends.
func serveUntil(t *testing.T, cfg app.Config, assets fstest.MapFS) (address string, stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	srv, err := app.New(ctx, cfg, assets, slog.New(slog.DiscardHandler))
	if err != nil {
		cancel()
		t.Fatalf("start server: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx) }()
	stop = sync.OnceFunc(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("server did not shut down cleanly: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("server did not shut down in time")
		}
	})
	t.Cleanup(stop)
	return "http://" + srv.Addr(), stop
}

func get(t *testing.T, url string) (*http.Response, string) {
	t.Helper()
	client := http.Client{Timeout: 10 * time.Second}
	res, err := client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res, string(body)
}

func wantStatus(t *testing.T, url string, want int) {
	t.Helper()
	if res, body := get(t, url); res.StatusCode != want {
		t.Errorf("GET %s = %d, want %d; body: %s", url, res.StatusCode, want, body)
	}
}

func TestServerIsLiveAndReady(t *testing.T) {
	dbURL, _ := testdb.New(t)
	base := start(t, dbURL, builtFrontend)
	wantStatus(t, base+"/healthz", http.StatusOK)
	wantStatus(t, base+"/readyz", http.StatusOK)
}

func TestLosingTheDatabaseMakesTheServerUnreadyButNotDead(t *testing.T) {
	dbURL, drop := testdb.New(t)
	base := start(t, dbURL, builtFrontend)
	drop()
	wantStatus(t, base+"/readyz", http.StatusServiceUnavailable)
	wantStatus(t, base+"/healthz", http.StatusOK)
}

func TestReplicasCanMigrateAnEmptyDatabaseTogether(t *testing.T) {
	dbURL, _ := testdb.New(t)
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for range cap(errs) {
		wg.Go(func() {
			srv, err := app.New(t.Context(), app.Config{Addr: "127.0.0.1:0", DatabaseURL: dbURL, EncryptionKey: key},
				builtFrontend, slog.New(slog.DiscardHandler))
			if err == nil {
				err = srv.Close()
			}
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("replica failed to start: %v", err)
		}
	}

	conn, err := pgx.Connect(t.Context(), dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	if _, err := conn.Exec(t.Context(), "SELECT id, issuer, subject FROM users"); err != nil {
		t.Errorf("schema was not applied: %v", err)
	}
}

// A replica often starts together with its database.
func TestStartWaitsForADatabaseThatComesUpLate(t *testing.T) {
	dbURL, _ := testdb.New(t)
	u, err := url.Parse(dbURL)
	if err != nil {
		t.Fatal(err)
	}
	// Reserve an address, so that it refuses connections at first.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr, database := ln.Addr().String(), u.Host
	_ = ln.Close()
	late := time.AfterFunc(1500*time.Millisecond, func() { forward(t, addr, database) })
	defer late.Stop()

	u.Host = addr
	wantStatus(t, start(t, u.String(), builtFrontend)+"/readyz", http.StatusOK)
}

// forward passes connections to addr on to target until the test ends.
func forward(t *testing.T, addr, target string) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Errorf("open the late database address: %v", err)
		return
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			in, err := ln.Accept()
			if err != nil {
				return
			}
			out, err := net.Dial("tcp", target)
			if err != nil {
				_ = in.Close()
				continue
			}
			go func() { _, _ = io.Copy(out, in); _ = out.Close() }()
			go func() { _, _ = io.Copy(in, out); _ = in.Close() }()
		}
	}()
}

func TestStartFailsWithoutADatabase(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	srv, err := app.New(ctx, app.Config{
		Addr:          "127.0.0.1:0",
		DatabaseURL:   "postgres://demux:hunter2@127.0.0.1:1/demux",
		EncryptionKey: key,
	}, builtFrontend, slog.New(slog.DiscardHandler))
	if err == nil {
		_ = srv.Close()
		t.Fatal("server started without a database")
	}
	if !strings.Contains(err.Error(), "connection refused") {
		t.Errorf("error does not give the cause: %v", err)
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Errorf("error reveals the database password: %v", err)
	}
}

func TestFrontend(t *testing.T) {
	dbURL, _ := testdb.New(t)
	base := start(t, dbURL, builtFrontend)

	for _, path := range []string{"/", "/tenants/42"} {
		t.Run("app page "+path, func(t *testing.T) {
			res, body := get(t, base+path)
			if res.StatusCode != http.StatusOK || !strings.Contains(body, "<title>knot-demux</title>") {
				t.Errorf("status %d, body %q; want the app page", res.StatusCode, body)
			}
			if got := res.Header.Get("Cache-Control"); got != "no-cache" {
				t.Errorf("Cache-Control = %q, want no-cache so that new releases are picked up", got)
			}
			if got := res.Header.Get("Content-Security-Policy"); !strings.Contains(got, "frame-ancestors 'none'") {
				t.Errorf("Content-Security-Policy = %q, want framing to be forbidden", got)
			}
		})
	}
	t.Run("hashed asset", func(t *testing.T) {
		res, body := get(t, base+"/assets/app-abc123.js")
		if res.StatusCode != http.StatusOK || body != "console.log('app')" {
			t.Errorf("status %d, body %q", res.StatusCode, body)
		}
		if got := res.Header.Get("Cache-Control"); !strings.Contains(got, "immutable") {
			t.Errorf("Cache-Control = %q, want immutable", got)
		}
	})
	t.Run("missing asset", func(t *testing.T) {
		wantStatus(t, base+"/assets/gone.js", http.StatusNotFound)
	})
	t.Run("posting to a page", func(t *testing.T) {
		client := http.Client{Timeout: 10 * time.Second}
		res, err := client.Post(base+"/", "text/plain", nil)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("POST / = %d, want 405", res.StatusCode)
		}
	})
}

func TestMissingFrontendBuildIsExplained(t *testing.T) {
	dbURL, _ := testdb.New(t)
	base := start(t, dbURL, fstest.MapFS{".gitkeep": {}})
	res, body := get(t, base+"/")
	if res.StatusCode != http.StatusServiceUnavailable || !strings.Contains(body, "make web") {
		t.Errorf("status %d, body %q; want 503 naming `make web`", res.StatusCode, body)
	}
}
