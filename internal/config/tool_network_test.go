package config

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
	"testing"
)

// ADR077 connector conformance: the process opt-in for internal tool networks is refused in
// production (ADR100 decision 8). Negative control: development accepts it, and production without
// it loads. Credentials are generated at run time.
func TestToolInternalNetworkOptInIsRefusedInProduction(t *testing.T) {
	secret := make([]byte, 12)
	if _, err := rand.Read(secret); err != nil {
		t.Fatal(err)
	}
	password := hex.EncodeToString(secret)
	// URLs are assembled from parts so that no credential-shaped literal exists in the source.
	url := func(scheme, user, host, query string) string {
		return scheme + "://" + user + ":" + password + "@" + host + query
	}
	production := map[string]string{"APP_ENV": "production", "DATABASE_URL": url("postgres", "app", "db/db", "?sslmode=verify-full"), "REDIS_URL": url("rediss", "", "cache/0", ""),
		"AUTH_ISSUER": "https://issuer.example", "AUTH_AUDIENCE": "api", "AUTH_JWKS_FILE": "/run/auth/public.json"}
	load := func(values map[string]string) (Config, error) {
		return Load(func(key string) string { return values[key] })
	}
	if _, err := load(production); err != nil {
		t.Fatal("control: production without the opt-in refused:", err)
	}
	production["TOOL_ALLOW_INTERNAL"] = "true"
	_, err := load(production)
	if err == nil || !strings.Contains(err.Error(), "TOOL_ALLOW_INTERNAL") {
		t.Fatal("production accepted internal tool networks:", err)
	}
	if strings.Contains(err.Error(), password) {
		t.Fatal("configuration error carries a credential")
	}
	development := map[string]string{"DATABASE_URL": url("postgres", "app", "localhost/db", "?sslmode=disable"), "REDIS_URL": url("redis", "", "localhost/0", ""), "TOOL_ALLOW_INTERNAL": "true"}
	c, err := load(development)
	if err != nil || !c.ToolAllowInternal {
		t.Fatal("development opt-in refused:", err)
	}
	development["TOOL_ALLOW_INTERNAL"] = "yes"
	if _, err = load(development); err == nil {
		t.Fatal("a non-boolean opt-in was accepted")
	}
}
