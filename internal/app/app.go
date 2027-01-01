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
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/cypherfox/knot-demux/internal/db"
	"github.com/cypherfox/knot-demux/internal/forward"
	"github.com/cypherfox/knot-demux/internal/knot"
	"github.com/cypherfox/knot-demux/internal/receiver"
	"github.com/cypherfox/knot-demux/internal/secret"
)

// shutdownTimeout is how long running requests may take to finish. It stays
// below Kubernetes' default grace period of 30 seconds.
const shutdownTimeout = 20 * time.Second

// databaseWait is how long a starting server waits for its database.
const databaseWait = 30 * time.Second

// Server is a knot-demux replica that is listening but not yet serving.
type Server struct {
	ln   net.Listener
	pool *pgxpool.Pool
	http *http.Server
	fwd  *forward.Forwarder
}

// New migrates the database and starts listening. The caller must call Serve
// or Close. assets is the built frontend.
func New(ctx context.Context, cfg Config, assets fs.FS, log *slog.Logger) (*Server, error) {
	secrets, err := secret.NewBox(cfg.EncryptionKey)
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
	fwd := forward.New(forward.Config{
		Store:     &routeStore{pool: pool, queries: db.New(pool), secrets: secrets, log: log},
		Knot:      knot.NewClient(cfg.KnotURL),
		Receivers: receiver.Rules{Allowed: cfg.AllowedReceivers, Lookup: cfg.LookupHost, Connect: cfg.ConnectReceiver},
		CAs:       cfg.ReceiverCAs,
		HookToken: cfg.HookToken,
		Now:       now,
		Log:       log,
	})
	return &Server{
		ln:   ln,
		pool: pool,
		fwd:  fwd,
		http: &http.Server{
			Handler:           routes(cfg, pool, secrets, assets, fwd, log),
			ReadHeaderTimeout: 10 * time.Second,
			ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
		},
	}, nil
}

// Addr is the address the server listens on.
func (s *Server) Addr() string { return s.ln.Addr().String() }

// Close releases a server that was never served.
func (s *Server) Close() error {
	s.pool.Close()
	return s.ln.Close()
}

// Serve handles requests and forwards events until ctx ends, then lets running
// requests and deliveries finish.
func (s *Server) Serve(ctx context.Context) error {
	defer s.pool.Close()
	ctx, stopForwarding := context.WithCancel(ctx)
	forwarded := make(chan struct{})
	go func() {
		defer close(forwarded)
		s.fwd.Run(ctx)
	}()
	defer func() {
		stopForwarding()
		<-forwarded
	}()
	failed := make(chan error, 1)
	go func() { failed <- s.http.Serve(s.ln) }()
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	if err := s.http.Shutdown(stop); err != nil {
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
