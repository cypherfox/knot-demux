package app_test

import (
	"maps"
	"reflect"
	"strings"
	"testing"

	"github.com/cypherfox/knot-demux/internal/app"
)

func env(vars map[string]string) func(string) string {
	return func(k string) string { return vars[k] }
}

// testKey is 32 bytes in base64.
const testKey = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="

// with returns the smallest valid environment, changed by vars.
func with(vars map[string]string) func(string) string {
	all := map[string]string{
		"DEMUX_DATABASE_URL":   "postgres://db/demux",
		"DEMUX_PUBLIC_URL":     "https://demux.example.com",
		"DEMUX_OIDC_ISSUER":    "https://idp.example.com",
		"DEMUX_OIDC_CLIENT_ID": "demux",
		"DEMUX_ENCRYPTION_KEY": testKey,
		"DEMUX_KNOT_URL":       "https://knot.example.com/",
		"DEMUX_HOOK_TOKEN":     "0123456789abcdef",
	}
	maps.Copy(all, vars)
	return env(all)
}

func TestConfigDefaults(t *testing.T) {
	cfg, err := app.LoadConfig(with(nil))
	if err != nil {
		t.Fatal(err)
	}
	want := app.Config{
		Addr:        ":8080",
		MetricsAddr: ":9090",
		DatabaseURL: "postgres://db/demux",
		PublicURL:   "https://demux.example.com",
		OIDC: app.OIDCConfig{
			Issuer:   "https://idp.example.com",
			ClientID: "demux",
			Scopes:   []string{"openid", "profile", "email"},
		},
		MaxTenantsPerUser:       10,
		MaxSinksPerTenant:       50,
		MaxSubscriptionsPerSink: 500,
		KnotURL:                 "https://knot.example.com",
		HookToken:               "0123456789abcdef",
		EncryptionKey:           key,
	}
	if !reflect.DeepEqual(cfg, want) {
		t.Errorf("config = %+v, want %+v", cfg, want)
	}
}

func TestConfigReadsOptionalSettings(t *testing.T) {
	cfg, err := app.LoadConfig(with(map[string]string{
		"DEMUX_ADDR":                       "127.0.0.1:9000",
		"DEMUX_METRICS_ADDR":               "127.0.0.1:9001",
		"DEMUX_PUBLIC_URL":                 "http://demux/",
		"DEMUX_OIDC_CLIENT_SECRET":         "s3cret",
		"DEMUX_OIDC_SCOPES":                "openid groups",
		"DEMUX_OIDC_REQUIRED_CLAIM":        "groups",
		"DEMUX_OIDC_REQUIRED_VALUE":        "demux",
		"DEMUX_MAX_TENANTS_PER_USER":       "3",
		"DEMUX_MAX_SINKS_PER_TENANT":       "4",
		"DEMUX_MAX_SUBSCRIPTIONS_PER_SINK": "5",
		"DEMUX_ALLOWED_RECEIVERS":          "receiver.internal, 10.1.0.0/16",
		"DEMUX_PREVIOUS_ENCRYPTION_KEY":    testKey,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if string(cfg.PreviousEncryptionKey) != string(key) || cfg.MaxTenantsPerUser != 3 || cfg.MaxSinksPerTenant != 4 || cfg.MaxSubscriptionsPerSink != 5 ||
		cfg.AllowedReceivers.String() != "receiver.internal 10.1.0.0/16" || cfg.Addr != "127.0.0.1:9000" || cfg.MetricsAddr != "127.0.0.1:9001" || cfg.PublicURL != "http://demux" || !reflect.DeepEqual(cfg.OIDC, app.OIDCConfig{
		Issuer: "https://idp.example.com", ClientID: "demux", ClientSecret: "s3cret",
		Scopes: []string{"openid", "groups"}, RequiredClaim: "groups", RequiredValue: "demux",
	}) {
		t.Errorf("config = %+v", cfg)
	}
}

func TestConfigRejects(t *testing.T) {
	for name, tc := range map[string]struct {
		vars  map[string]string
		named string
	}{
		"no database":           {map[string]string{"DEMUX_DATABASE_URL": ""}, "DEMUX_DATABASE_URL"},
		"no public URL":         {map[string]string{"DEMUX_PUBLIC_URL": ""}, "DEMUX_PUBLIC_URL"},
		"public URL, no scheme": {map[string]string{"DEMUX_PUBLIC_URL": "demux.example.com"}, "DEMUX_PUBLIC_URL"},
		"public URL with path":  {map[string]string{"DEMUX_PUBLIC_URL": "https://example.com/demux"}, "DEMUX_PUBLIC_URL"},
		"no issuer":             {map[string]string{"DEMUX_OIDC_ISSUER": ""}, "DEMUX_OIDC_ISSUER"},
		"no client ID":          {map[string]string{"DEMUX_OIDC_CLIENT_ID": ""}, "DEMUX_OIDC_CLIENT_ID"},
		"scopes without openid": {map[string]string{"DEMUX_OIDC_SCOPES": "profile"}, "DEMUX_OIDC_SCOPES"},
		// Half a rule must not silently let everyone in.
		"claim without value":  {map[string]string{"DEMUX_OIDC_REQUIRED_CLAIM": "groups"}, "DEMUX_OIDC_REQUIRED_VALUE"},
		"limit is no number":   {map[string]string{"DEMUX_MAX_TENANTS_PER_USER": "many"}, "DEMUX_MAX_TENANTS_PER_USER"},
		"no encryption key":    {map[string]string{"DEMUX_ENCRYPTION_KEY": ""}, "DEMUX_ENCRYPTION_KEY"},
		"short encryption key": {map[string]string{"DEMUX_ENCRYPTION_KEY": "c2hvcnQ="}, "DEMUX_ENCRYPTION_KEY"},
		"key is not base64":    {map[string]string{"DEMUX_ENCRYPTION_KEY": "a secret of exactly 32 characters"}, "DEMUX_ENCRYPTION_KEY"},
		"short previous key":   {map[string]string{"DEMUX_PREVIOUS_ENCRYPTION_KEY": "c2hvcnQ="}, "DEMUX_PREVIOUS_ENCRYPTION_KEY"},
		"no Knot URL":          {map[string]string{"DEMUX_KNOT_URL": ""}, "DEMUX_KNOT_URL"},
		"Knot URL is no URL":   {map[string]string{"DEMUX_KNOT_URL": "knot.example.com"}, "DEMUX_KNOT_URL"},
		"no hook token":        {map[string]string{"DEMUX_HOOK_TOKEN": ""}, "DEMUX_HOOK_TOKEN"},
		"short hook token":     {map[string]string{"DEMUX_HOOK_TOKEN": "guess me"}, "DEMUX_HOOK_TOKEN"},
		"hook token, no ASCII": {map[string]string{"DEMUX_HOOK_TOKEN": "0123456789abcdefé"}, "DEMUX_HOOK_TOKEN"},
		"sink limit no number": {map[string]string{"DEMUX_MAX_SINKS_PER_TENANT": "x"}, "DEMUX_MAX_SINKS_PER_TENANT"},
		"bad exception":        {map[string]string{"DEMUX_ALLOWED_RECEIVERS": "10.0.0.0/99"}, "DEMUX_ALLOWED_RECEIVERS"},
		"limit is negative":    {map[string]string{"DEMUX_MAX_TENANTS_PER_USER": "-1"}, "DEMUX_MAX_TENANTS_PER_USER"},
		"value without claim":  {map[string]string{"DEMUX_OIDC_REQUIRED_VALUE": "demux"}, "DEMUX_OIDC_REQUIRED_CLAIM"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := app.LoadConfig(with(tc.vars))
			if err == nil || !strings.Contains(err.Error(), tc.named) {
				t.Errorf("error = %v, want one naming %s", err, tc.named)
			}
		})
	}
}

func TestConfigErrorsDoNotRevealTheKey(t *testing.T) {
	_, err := app.LoadConfig(with(map[string]string{"DEMUX_ENCRYPTION_KEY": "c2hvcnQ="}))
	if err == nil || strings.Contains(err.Error(), "c2hvcnQ") {
		t.Errorf("error = %v", err)
	}
}
