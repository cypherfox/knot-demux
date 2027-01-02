package app

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/cypherfox/knot-demux/internal/db"
	"github.com/cypherfox/knot-demux/internal/knot"
	"github.com/cypherfox/knot-demux/internal/receiver"
	"github.com/cypherfox/knot-demux/internal/secret"
)

const contentSecurityPolicy = "default-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'; object-src 'none'"

func routes(cfg Config, pool *pgxpool.Pool, secrets *secret.Box, assets fs.FS, hook http.Handler, log *slog.Logger) http.Handler {
	queries := db.New(pool)
	login := newLogin(cfg, pool, queries, log)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := pool.Ping(ctx); err != nil {
			log.Warn("not ready: database is unreachable", "error", err)
			http.Error(w, "database is unreachable", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /auth/login", login.start)
	mux.HandleFunc("GET /auth/callback", login.finish)
	mux.Handle("GET /knot/events", hook)
	mux.Handle("/api/", (&apiServer{
		login: login, queries: queries, pool: pool, log: log, maxTenants: cfg.MaxTenantsPerUser,
		maxSinks: cfg.MaxSinksPerTenant, secrets: secrets,
		maxSubscriptions: cfg.MaxSubscriptionsPerSink, knot: knot.NewClient(cfg.KnotURL),
		receivers: receiver.Rules{Allowed: cfg.AllowedReceivers, Lookup: cfg.LookupHost},
	}).handler())
	mux.Handle("/", frontend(assets))
	return securityHeaders(mux)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(w, r)
	})
}

// frontend serves the built files. Every other path gets the app page, whose
// router picks the view. Files under assets/ have a hash in their name, so
// browsers may keep them, and a missing one is an error.
func frontend(assets fs.FS) http.Handler {
	files := http.FileServerFS(assets)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		path := strings.TrimPrefix(r.URL.Path, "/")
		info, err := fs.Stat(assets, path)
		exists := err == nil && !info.IsDir()
		if strings.HasPrefix(path, "assets/") {
			if !exists {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			files.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		if exists && path != "index.html" {
			files.ServeHTTP(w, r)
			return
		}
		page, err := fs.ReadFile(assets, "index.html")
		if errors.Is(err, fs.ErrNotExist) {
			http.Error(w, "the frontend is not built: run `make web`", http.StatusServiceUnavailable)
			return
		}
		if err != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(page)
	})
}
