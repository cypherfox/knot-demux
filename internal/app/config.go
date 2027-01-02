package app

import (
	"cmp"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cypherfox/knot-demux/internal/receiver"
	"github.com/cypherfox/knot-demux/internal/secret"
)

// minHookToken keeps the token from being guessed.
const minHookToken = 16

// Config holds the server's settings.
type Config struct {
	Addr string
	// MetricsAddr serves the metrics, if set.
	MetricsAddr string
	DatabaseURL string
	// PublicURL is the address browsers use, without a trailing slash.
	PublicURL string
	OIDC      OIDCConfig
	// MaxTenantsPerUser limits how many existing tenants one user has created.
	MaxTenantsPerUser int
	// MaxSinksPerTenant limits the sinks of one tenant.
	MaxSinksPerTenant int
	// MaxSubscriptionsPerSink limits the pages of one sink.
	MaxSubscriptionsPerSink int
	// KnotURL is the address of the Knot instance, without a trailing slash.
	KnotURL string
	// HookToken is what Knot must present to send events. Without one, all
	// connections are refused.
	HookToken string
	// EncryptionKey protects the secrets in the database. It has 32 bytes.
	EncryptionKey []byte
	// PreviousEncryptionKey still reads what it has encrypted, or is nil.
	PreviousEncryptionKey []byte
	// AllowedReceivers are the operator's exceptions from the address rules.
	AllowedReceivers receiver.Exceptions
	// LookupHost replaces DNS in tests.
	LookupHost receiver.LookupFunc
	// ConnectReceiver replaces the network in tests.
	ConnectReceiver receiver.ConnectFunc
	// ReceiverCAs replaces the trusted certificate authorities in tests.
	ReceiverCAs *x509.CertPool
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
		MetricsAddr: cmp.Or(getenv("DEMUX_METRICS_ADDR"), ":9090"),
		DatabaseURL: getenv("DEMUX_DATABASE_URL"),
		HookToken:   getenv("DEMUX_HOOK_TOKEN"),
		KnotURL:     strings.TrimSuffix(getenv("DEMUX_KNOT_URL"), "/"),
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
		"DEMUX_DATABASE_URL", "DEMUX_PUBLIC_URL", "DEMUX_OIDC_ISSUER", "DEMUX_OIDC_CLIENT_ID", "DEMUX_ENCRYPTION_KEY",
		"DEMUX_KNOT_URL", "DEMUX_HOOK_TOKEN",
	} {
		if getenv(name) == "" {
			return Config{}, fmt.Errorf("%s is required", name)
		}
	}
	for name, limit := range map[string]struct {
		value    *int
		standard string
	}{
		"DEMUX_MAX_TENANTS_PER_USER":       {&cfg.MaxTenantsPerUser, "10"},
		"DEMUX_MAX_SINKS_PER_TENANT":       {&cfg.MaxSinksPerTenant, "50"},
		"DEMUX_MAX_SUBSCRIPTIONS_PER_SINK": {&cfg.MaxSubscriptionsPerSink, "500"},
	} {
		n, err := strconv.Atoi(cmp.Or(getenv(name), limit.standard))
		if err != nil || n < 0 {
			return Config{}, fmt.Errorf("%s must be a whole number, 0 or more", name)
		}
		*limit.value = n
	}
	if len(cfg.HookToken) < minHookToken || strings.ContainsFunc(cfg.HookToken, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return Config{}, fmt.Errorf("DEMUX_HOOK_TOKEN must have at least %d characters, all printable ASCII without spaces", minHookToken)
	}
	var err error
	if cfg.EncryptionKey, err = base64.StdEncoding.DecodeString(getenv("DEMUX_ENCRYPTION_KEY")); err != nil || len(cfg.EncryptionKey) != secret.KeySize {
		return Config{}, errors.New("DEMUX_ENCRYPTION_KEY must be 32 bytes in base64: create one with `openssl rand -base64 32`")
	}
	if previous := getenv("DEMUX_PREVIOUS_ENCRYPTION_KEY"); previous != "" {
		if cfg.PreviousEncryptionKey, err = base64.StdEncoding.DecodeString(previous); err != nil || len(cfg.PreviousEncryptionKey) != secret.KeySize {
			return Config{}, errors.New("DEMUX_PREVIOUS_ENCRYPTION_KEY must be empty or 32 bytes in base64, as DEMUX_ENCRYPTION_KEY was before")
		}
	}
	if cfg.AllowedReceivers, err = receiver.ParseExceptions(getenv("DEMUX_ALLOWED_RECEIVERS")); err != nil {
		return Config{}, fmt.Errorf("DEMUX_ALLOWED_RECEIVERS: %w", err)
	}
	for name, address := range map[string]string{"DEMUX_PUBLIC_URL": cfg.PublicURL, "DEMUX_KNOT_URL": cfg.KnotURL} {
		u, err := url.Parse(address)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" ||
			address != u.Scheme+"://"+u.Host {
			return Config{}, fmt.Errorf("%s must look like https://host.example.com, without a path", name)
		}
	}
	if !slices.Contains(cfg.OIDC.Scopes, "openid") {
		return Config{}, errors.New("DEMUX_OIDC_SCOPES must include openid")
	}
	if (cfg.OIDC.RequiredClaim == "") != (cfg.OIDC.RequiredValue == "") {
		return Config{}, errors.New("set DEMUX_OIDC_REQUIRED_CLAIM and DEMUX_OIDC_REQUIRED_VALUE together")
	}
	return cfg, nil
}
