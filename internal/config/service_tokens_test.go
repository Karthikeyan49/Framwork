package config

import (
	"net/url"
	"testing"
)

// dsn builds credential-bearing test URLs at runtime so no secret-shaped literal is committed.
func dsn(scheme, user, password, host, path, query string) string {
	return (&url.URL{Scheme: scheme, User: url.UserPassword(user, password), Host: host, Path: path, RawQuery: query}).String()
}

func TestServiceTokenKeyFileIsOptInAndBounded(t *testing.T) {
	base := map[string]string{"DATABASE_URL": dsn("postgres", "app", "private", "localhost", "/db", "sslmode=disable"), "REDIS_URL": dsn("redis", "", "private", "localhost:6379", "/0", ""), "AUTH_ISSUER": "https://issuer.example", "AUTH_AUDIENCE": "api", "AUTH_JWKS_FILE": "/run/auth/public.json"}
	load := func(updates map[string]string) (Config, error) {
		values := map[string]string{}
		for k, v := range base {
			values[k] = v
		}
		for k, v := range updates {
			values[k] = v
		}
		return Load(func(key string) string { return values[key] })
	}
	// Negative control: without the variable service principals stay off.
	if c, err := load(nil); err != nil || c.ServiceTokenKeyFile != "" {
		t.Fatal("default configuration changed", err)
	}
	if c, err := load(map[string]string{"SERVICE_TOKEN_KEY_FILE": "/run/framework/service-token.key"}); err != nil || c.ServiceTokenKeyFile == "" {
		t.Fatal("explicit key file refused", err)
	}
	if _, err := load(map[string]string{"SERVICE_TOKEN_KEY_FILE": "bad\x00path"}); err == nil {
		t.Fatal("NUL path accepted")
	}
	production := map[string]string{"APP_ENV": "production", "DATABASE_URL": dsn("postgres", "app", "private", "db", "/db", "sslmode=verify-full"), "REDIS_URL": dsn("rediss", "", "private", "cache:6379", "/0", ""), "SERVICE_TOKEN_KEY_FILE": ".local/identity/service-token.key"}
	if _, err := load(production); err == nil {
		t.Fatal("production accepted a development key location")
	}
}
