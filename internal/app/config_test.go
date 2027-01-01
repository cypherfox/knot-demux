package app_test

import (
	"strings"
	"testing"

	"github.com/cypherfox/knot-demux/internal/app"
)

func env(vars map[string]string) func(string) string {
	return func(k string) string { return vars[k] }
}

func TestConfigRequiresDatabaseURL(t *testing.T) {
	_, err := app.LoadConfig(env(nil))
	if err == nil || !strings.Contains(err.Error(), "DEMUX_DATABASE_URL") {
		t.Fatalf("error = %v, want one naming DEMUX_DATABASE_URL", err)
	}
}

func TestConfigDefaultsToPort8080(t *testing.T) {
	cfg, err := app.LoadConfig(env(map[string]string{"DEMUX_DATABASE_URL": "postgres://db/demux"}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != ":8080" || cfg.DatabaseURL != "postgres://db/demux" {
		t.Fatalf("config = %+v", cfg)
	}
}

func TestConfigReadsListenAddress(t *testing.T) {
	cfg, err := app.LoadConfig(env(map[string]string{
		"DEMUX_DATABASE_URL": "postgres://db/demux",
		"DEMUX_ADDR":         "127.0.0.1:9000",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addr != "127.0.0.1:9000" {
		t.Fatalf("addr = %q", cfg.Addr)
	}
}
