package app

import (
	"cmp"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Config holds the server's settings.
type Config struct {
	Addr        string
	DatabaseURL string
	// PublicURL is the address browsers use, without a trailing slash.
	PublicURL string
	OIDC      OIDCConfig
	// MaxTenantsPerUser limits how many existing tenants one user has created.
	MaxTenantsPerUser int
	// Now replaces the clock in tests.
	Now func() time.Time
}

// OIDCConfig describes the identity provider and who may log in.
type OIDCConfig struct {
	Issuer       string
	ClientID     string
	ClientSecret string // empty for a public client
	Scopes       []string
	// If RequiredClaim is set, only users whose claim of that name contains
	// RequiredValue may log in.
	RequiredClaim string
	RequiredValue string
}

// LoadConfig reads the settings from DEMUX_* environment variables.
func LoadConfig(getenv func(string) string) (Config, error) {
	cfg := Config{
		Addr:        cmp.Or(getenv("DEMUX_ADDR"), ":8080"),
		DatabaseURL: getenv("DEMUX_DATABASE_URL"),
		PublicURL:   strings.TrimSuffix(getenv("DEMUX_PUBLIC_URL"), "/"),
		OIDC: OIDCConfig{
			Issuer:        getenv("DEMUX_OIDC_ISSUER"),
			ClientID:      getenv("DEMUX_OIDC_CLIENT_ID"),
			ClientSecret:  getenv("DEMUX_OIDC_CLIENT_SECRET"),
			Scopes:        strings.Fields(cmp.Or(getenv("DEMUX_OIDC_SCOPES"), "openid profile email")),
			RequiredClaim: getenv("DEMUX_OIDC_REQUIRED_CLAIM"),
			RequiredValue: getenv("DEMUX_OIDC_REQUIRED_VALUE"),
		},
	}
	for _, name := range []string{
		"DEMUX_DATABASE_URL", "DEMUX_PUBLIC_URL", "DEMUX_OIDC_ISSUER", "DEMUX_OIDC_CLIENT_ID",
	} {
		if getenv(name) == "" {
			return Config{}, fmt.Errorf("%s is required", name)
		}
	}
	limit, err := strconv.Atoi(cmp.Or(getenv("DEMUX_MAX_TENANTS_PER_USER"), "10"))
	if err != nil || limit < 0 {
		return Config{}, errors.New("DEMUX_MAX_TENANTS_PER_USER must be a whole number, 0 or more")
	}
	cfg.MaxTenantsPerUser = limit
	u, err := url.Parse(cfg.PublicURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" ||
		cfg.PublicURL != u.Scheme+"://"+u.Host {
		return Config{}, errors.New("DEMUX_PUBLIC_URL must look like https://demux.example.com, without a path")
	}
	if !slices.Contains(cfg.OIDC.Scopes, "openid") {
		return Config{}, errors.New("DEMUX_OIDC_SCOPES must include openid")
	}
	if (cfg.OIDC.RequiredClaim == "") != (cfg.OIDC.RequiredValue == "") {
		return Config{}, errors.New("set DEMUX_OIDC_REQUIRED_CLAIM and DEMUX_OIDC_REQUIRED_VALUE together")
	}
	return cfg, nil
}
