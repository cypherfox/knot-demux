// Command knot-demux forwards Knot page events to the sinks of its tenants.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/cypherfox/knot-demux/internal/app"
	"github.com/cypherfox/knot-demux/internal/version"
	"github.com/cypherfox/knot-demux/web"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	log.Info("starting", "version", version.Current)
	if err := run(log); err != nil {
		log.Error("knot-demux stopped", "error", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cfg, err := app.LoadConfig(os.Getenv)
	if err != nil {
		return err
	}
	srv, err := app.New(ctx, cfg, web.Assets(), log)
	if err != nil {
		return err
	}
	log.Info("listening", "addr", srv.Addr())
	return srv.Serve(ctx)
}
