// Package app assembles and runs the knot-demux server.
package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/cypherfox/knot-demux/internal/db"
	"github.com/cypherfox/knot-demux/internal/forward"
	"github.com/cypherfox/knot-demux/internal/knot"
	"github.com/cypherfox/knot-demux/internal/receiver"
	"github.com/cypherfox/knot-demux/internal/secret"
)

// shutdownTimeout is how long running requests may take to finish. Together
// with the 5 seconds that the chart waits before it stops a pod, it stays below
// Kubernetes' default grace period of 30 seconds.
const shutdownTimeout = 20 * time.Second

// databaseWait is how long a starting server waits for its database.
const databaseWait = 30 * time.Second

// Server is a knot-demux replica that is listening but not yet serving.
type Server struct {
	ln   net.Listener
	pool *pgxpool.Pool
	http *http.Server
	fwd  *forward.Forwarder
	tidy func(context.Context)

	reencrypt func(context.Context)

	metricsLn net.Listener // nil for none
	metrics   *http.Server
}

// New migrates the database and starts listening. The caller must call Serve
// or Close. assets is the built frontend.
func New(ctx context.Context, cfg Config, assets fs.FS, log *slog.Logger) (*Server, error) {
	var previous [][]byte
	if cfg.PreviousEncryptionKey != nil {
		previous = append(previous, cfg.PreviousEncryptionKey)
	}
	secrets, err := secret.NewBox(cfg.EncryptionKey, previous...)
	if err != nil {
		return nil, err
	}
	if cfg.LookupHost == nil {
		cfg.LookupHost = receiver.LookupDNS
	}
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return nil, fmt.Errorf("configure database: %w", err)
	}
	if err := waitForDatabase(ctx, pool, log); err != nil {
		pool.Close()
		return nil, fmt.Errorf("connect to database: %w", err)
	}
	if err := checkRole(ctx, pool); err != nil {
		pool.Close()
		return nil, err
	}
	if err := migrate(ctx, pool); err != nil {
		pool.Close()
		return nil, fmt.Errorf("migrate database: %w", err)
	}
	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		pool.Close()
		return nil, err
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	// On a port of its own, which the ingress does not publish.
	var metricsLn net.Listener
	if cfg.MetricsAddr != "" {
		if metricsLn, err = net.Listen("tcp", cfg.MetricsAddr); err != nil {
			_ = ln.Close()
			pool.Close()
			return nil, err
		}
	}
	registry := prometheus.NewRegistry()
	registry.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	metrics := http.NewServeMux()
	metrics.Handle("GET /metrics", promhttp.HandlerFor(registry, promhttp.HandlerOpts{}))
	store := &routeStore{pool: pool, queries: db.New(pool), secrets: secrets, log: log}
	fwd := forward.New(forward.Config{
		Store:     store,
		Knot:      knot.NewClient(cfg.KnotURL),
		Receivers: receiver.Rules{Allowed: cfg.AllowedReceivers, Lookup: cfg.LookupHost, Connect: cfg.ConnectReceiver},
		CAs:       cfg.ReceiverCAs,
		HookToken: cfg.HookToken,
		Now:       now,
		Log:       log,
		Metrics:   registry,
	})
	errorLog := slog.NewLogLogger(log.Handler(), slog.LevelWarn)
	return &Server{
		ln:   ln,
		pool: pool,
		fwd:  fwd,
		http: &http.Server{
			Handler:           routes(cfg, pool, secrets, assets, fwd, log),
			ReadHeaderTimeout: 10 * time.Second,
			ErrorLog:          errorLog,
		},
		tidy: func(ctx context.Context) { tidyAuditLog(ctx, store, now, log) },
		reencrypt: func(ctx context.Context) {
			if previous != nil {
				reencrypt(ctx, store, log)
			}
		},
		metricsLn: metricsLn,
		metrics:   &http.Server{Handler: metrics, ReadHeaderTimeout: 10 * time.Second, ErrorLog: errorLog},
	}, nil
}

// Addr is the address the server listens on.
func (s *Server) Addr() string { return s.ln.Addr().String() }

// Close releases a server that was never served.
func (s *Server) Close() error {
	s.pool.Close()
	if s.metricsLn != nil {
		_ = s.metricsLn.Close()
	}
	return s.ln.Close()
}

// Serve handles requests and forwards events until ctx ends, then lets running
// requests and deliveries finish.
func (s *Server) Serve(ctx context.Context) error {
	defer s.pool.Close()
	ctx, stop := context.WithCancel(ctx)
	var background sync.WaitGroup
	background.Go(func() { s.fwd.Run(ctx) })
	background.Go(func() { s.tidy(ctx) })
	background.Go(func() { s.reencrypt(ctx) })
	failed := make(chan error, 2)
	if s.metricsLn != nil {
		go func() {
			if err := s.metrics.Serve(s.metricsLn); !errors.Is(err, http.ErrServerClosed) {
				failed <- err
			}
		}()
	}
	// The metrics stay until the last event is delivered.
	defer func() {
		stop()
		background.Wait()
		_ = s.metrics.Close()
	}()
	go func() { failed <- s.http.Serve(s.ln) }()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	limited, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	if err := s.http.Shutdown(limited); err != nil {
		return err
	}
	if err := <-failed; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// checkRole refuses roles to which Postgres does not apply row-level security,
// because the barrier between tenants would be missing without any sign of it.
func checkRole(ctx context.Context, pool *pgxpool.Pool) error {
	var bypasses bool
	err := pool.QueryRow(ctx, "SELECT rolsuper OR rolbypassrls FROM pg_roles WHERE rolname = current_user").Scan(&bypasses)
	if err != nil {
		return fmt.Errorf("check database role: %w", err)
	}
	if bypasses {
		return errors.New("the database role is a superuser or has BYPASSRLS, which would switch off row-level security: use an ordinary role that owns the database")
	}
	return nil
}

// waitForDatabase retries until the database answers, ctx ends or
// databaseWait is over. It returns the last connection error.
func waitForDatabase(ctx context.Context, pool *pgxpool.Pool, log *slog.Logger) error {
	deadline := time.Now().Add(databaseWait)
	for {
		err := pool.Ping(ctx)
		if err == nil || time.Now().After(deadline) {
			return err
		}
		log.Warn("waiting for the database", "error", err)
		select {
		case <-ctx.Done():
			return err
		case <-time.After(500 * time.Millisecond):
		}
	}
}
