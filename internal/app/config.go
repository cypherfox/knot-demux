package app

import "errors"

// Config holds the server's settings.
type Config struct {
	Addr        string
	DatabaseURL string
}

// LoadConfig reads the settings from DEMUX_* environment variables.
func LoadConfig(getenv func(string) string) (Config, error) {
	cfg := Config{Addr: getenv("DEMUX_ADDR"), DatabaseURL: getenv("DEMUX_DATABASE_URL")}
	if cfg.Addr == "" {
		cfg.Addr = ":8080"
	}
	if cfg.DatabaseURL == "" {
		return Config{}, errors.New("DEMUX_DATABASE_URL is required")
	}
	return cfg, nil
}
