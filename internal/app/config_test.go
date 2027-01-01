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

// with returns the smallest valid environment, changed by vars.
func with(vars map[string]string) func(string) string {
	all := map[string]string{
		"DEMUX_DATABASE_URL":   "postgres://db/demux",
		"DEMUX_PUBLIC_URL":     "https://demux.example.com",
		"DEMUX_OIDC_ISSUER":    "https://idp.example.com",
		"DEMUX_OIDC_CLIENT_ID": "demux",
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
		DatabaseURL: "postgres://db/demux",
		PublicURL:   "https://demux.example.com",
		OIDC: app.OIDCConfig{
			Issuer:   "https://idp.example.com",
			ClientID: "demux",
			Scopes:   []string{"openid", "profile", "email"},
		},
		MaxTenantsPerUser: 10,
	}
	if !reflect.DeepEqual(cfg, want) {
		t.Errorf("config = %+v, want %+v", cfg, want)
	}
}

func TestConfigReadsOptionalSettings(t *testing.T) {
	cfg, err := app.LoadConfig(with(map[string]string{
		"DEMUX_ADDR":                 "127.0.0.1:9000",
		"DEMUX_PUBLIC_URL":           "http://demux/",
		"DEMUX_OIDC_CLIENT_SECRET":   "s3cret",
		"DEMUX_OIDC_SCOPES":          "openid groups",
		"DEMUX_OIDC_REQUIRED_CLAIM":  "groups",
		"DEMUX_OIDC_REQUIRED_VALUE":  "demux",
		"DEMUX_MAX_TENANTS_PER_USER": "3",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MaxTenantsPerUser != 3 || cfg.Addr != "127.0.0.1:9000" || cfg.PublicURL != "http://demux" || !reflect.DeepEqual(cfg.OIDC, app.OIDCConfig{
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
		"claim without value": {map[string]string{"DEMUX_OIDC_REQUIRED_CLAIM": "groups"}, "DEMUX_OIDC_REQUIRED_VALUE"},
		"limit is no number":  {map[string]string{"DEMUX_MAX_TENANTS_PER_USER": "many"}, "DEMUX_MAX_TENANTS_PER_USER"},
		"limit is negative":   {map[string]string{"DEMUX_MAX_TENANTS_PER_USER": "-1"}, "DEMUX_MAX_TENANTS_PER_USER"},
		"value without claim": {map[string]string{"DEMUX_OIDC_REQUIRED_VALUE": "demux"}, "DEMUX_OIDC_REQUIRED_CLAIM"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := app.LoadConfig(with(tc.vars))
			if err == nil || !strings.Contains(err.Error(), tc.named) {
				t.Errorf("error = %v, want one naming %s", err, tc.named)
			}
		})
	}
}
