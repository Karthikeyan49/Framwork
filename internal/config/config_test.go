package config

import (
	"strings"
	"testing"
	"time"
)

func TestConfiguration(t *testing.T) {
	base := map[string]string{"DATABASE_URL": "postgres://app:private@localhost/db?sslmode=disable", "REDIS_URL": "redis://:private@localhost:6379/0", "AUTH_ISSUER": "https://issuer.example", "AUTH_AUDIENCE": "api", "AUTH_JWKS_FILE": "/run/auth/public.json"}
	cases := []struct {
		name      string
		updates   map[string]string
		wantError bool
	}{
		{"development", nil, false}, {"test", map[string]string{"APP_ENV": "test"}, false},
		{"unknown environment", map[string]string{"APP_ENV": "staging"}, true},
		{"missing dependency", map[string]string{"REDIS_URL": ""}, true},
		{"malformed URL", map[string]string{"DATABASE_URL": "postgres://%"}, true},
		{"production insecure", map[string]string{"APP_ENV": "production"}, true},
		{"production secure", map[string]string{"APP_ENV": "production", "DATABASE_URL": "postgres://app:private@db/db?sslmode=verify-full", "REDIS_URL": "rediss://:private@cache:6379/0"}, false},
		{"production no password", map[string]string{"APP_ENV": "production", "DATABASE_URL": "postgres://app@db/db?sslmode=verify-full"}, true},
		{"wildcard CORS", map[string]string{"CORS_ORIGINS": "*"}, true},
		{"CORS path", map[string]string{"CORS_ORIGINS": "https://example.com/path"}, true},
		{"exact CORS", map[string]string{"CORS_ORIGINS": "http://localhost:5173"}, false},
		{"bad address", map[string]string{"HTTP_ADDR": "invalid"}, true},
		{"command batches enabled", map[string]string{"COMMAND_BATCHES_ENABLED": "true", "COMMAND_BATCH_MAX_STEPS": "50000", "COMMAND_BATCH_MAX_BYTES": "16777216"}, false},
		{"invalid batch flag", map[string]string{"COMMAND_BATCHES_ENABLED": "yes"}, true},
		{"invalid batch step limit", map[string]string{"COMMAND_BATCH_MAX_STEPS": "50001"}, true},
		{"invalid batch byte limit", map[string]string{"COMMAND_BATCH_MAX_BYTES": "16777217"}, true},
		{"production batch preview", map[string]string{"APP_ENV": "production", "COMMAND_BATCHES_ENABLED": "true"}, true},
		{"invalid log level", map[string]string{"LOG_LEVEL": "verbose"}, true},
		{"invalid telemetry", map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://user:secret@collector"}, true},
		{"bad event flag", map[string]string{"EVENTS_ENABLED": "maybe"}, true},
		{"bad workflow flag", map[string]string{"WORKFLOWS_ENABLED": "maybe"}, true},
		{"production preview workflow", map[string]string{"APP_ENV": "production", "DATABASE_URL": "postgres://app:private@db/db?sslmode=verify-full", "REDIS_URL": "rediss://:private@cache:6379/0", "WORKFLOWS_ENABLED": "true"}, true},
		{"production preview events", map[string]string{"APP_ENV": "production", "DATABASE_URL": "postgres://app:private@db/db?sslmode=verify-full", "REDIS_URL": "rediss://:private@cache:6379/0", "EVENTS_ENABLED": "true"}, true},
		{"dedicated broker", map[string]string{"EVENT_REDIS_URL": "redis://event_worker:private@localhost:6379/0"}, false},
		{"secondary worker broker", map[string]string{"WORKER_DATABASE_URL": "postgres://tenant_worker:private@localhost/db?sslmode=disable", "EVENT_REDIS_URL": "redis://event_tenant_worker:private@localhost:6379/0"}, false},
		{"ambient broker admin", map[string]string{"EVENT_REDIS_URL": "redis://:private@localhost:6379/0"}, true},
		{"named broker admin", map[string]string{"EVENT_REDIS_URL": "redis://event_operator:private@localhost:6379/0"}, true},
		{"AI provider file in development", map[string]string{"AI_PROVIDER_FILE": "/run/ai/provider.json"}, false},
		{"AI provider file in test", map[string]string{"APP_ENV": "test", "AI_PROVIDER_FILE": "/run/ai/provider.json"}, false},
		{"AI provider file with NUL", map[string]string{"AI_PROVIDER_FILE": "/run/ai/\x00provider.json"}, true},
		{"AI provider file too long", map[string]string{"AI_PROVIDER_FILE": "/" + strings.Repeat("a", 4096)}, true},
		{"AI provider file in production", map[string]string{"APP_ENV": "production", "DATABASE_URL": "postgres://app:private@db/db?sslmode=verify-full", "REDIS_URL": "rediss://:private@cache:6379/0", "AI_PROVIDER_FILE": "/run/ai/provider.json"}, true},
		{"broker credential alias", map[string]string{"EVENT_REDIS_URL": "redis://event_worker:private@localhost:6379/0?password=override"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			values := map[string]string{}
			for k, v := range base {
				values[k] = v
			}
			for k, v := range tc.updates {
				values[k] = v
			}
			_, err := Load(func(k string) string { return values[k] })
			if (err != nil) != tc.wantError {
				t.Fatalf("error=%v wantError=%v", err, tc.wantError)
			}
			if err != nil && strings.Contains(err.Error(), "private") {
				t.Fatal("credential in error")
			}
		})
	}
}

func TestAPIDatabaseConcurrencyBounds(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want int
	}{
		{"", 4}, {"1", 1}, {"4", 4}, {"10", 10},
		{"0", 0}, {"-1", 0}, {"11", 0}, {"four", 0}, {"4.0", 0}, {" 4", 0},
	} {
		t.Run("value="+tc.raw, func(t *testing.T) {
			values := map[string]string{"DATABASE_URL": "postgres://app:private@localhost/db?sslmode=disable", "REDIS_URL": "redis://:private@localhost:6379/0", "API_DB_CONCURRENCY": tc.raw}
			c, err := Load(func(k string) string { return values[k] })
			if tc.want == 0 {
				if err == nil || !strings.Contains(err.Error(), "API_DB_CONCURRENCY") {
					t.Fatal("invalid concurrency accepted or incorrectly classified")
				}
			} else if err != nil || c.APIConcurrency != tc.want {
				t.Fatal("valid concurrency rejected or changed")
			}
		})
	}
}

func TestSecondaryWorkerServiceBinding(t *testing.T) {
	base := map[string]string{"DATABASE_URL": "postgres://app:private@localhost/db?sslmode=disable", "REDIS_URL": "redis://:private@localhost:6379/0", "AUTH_ISSUER": "https://issuer.example", "AUTH_AUDIENCE": "api", "AUTH_JWKS_FILE": "/run/auth/public.json", "WORKER_DATABASE_URL": "postgres://tenant_worker:private@localhost/db?sslmode=disable", "EVENT_REDIS_URL": "redis://event_tenant_worker:private@localhost:6379/0"}
	c, err := Load(func(k string) string { return base[k] })
	if err != nil {
		t.Fatal(err)
	}
	if err = c.EventBinding("framework-worker"); err != nil {
		t.Fatal("matching secondary audience rejected", err)
	}
	c.EventRedisURL = "redis://event_other_worker:private@localhost:6379/0"
	if c.EventBinding("framework-worker") == nil {
		t.Fatal("foreign receiver audience accepted")
	}
}

func TestMigrationConfiguration(t *testing.T) {
	for _, tc := range []struct {
		name, environment, raw string
		invalid                bool
	}{
		{"missing", "development", "", true},
		{"development", "development", "postgres://migrator:private@localhost/db?sslmode=disable", false},
		{"production TLS required", "production", "postgres://migrator:private@db/db?sslmode=disable", true},
		{"production credentials required", "production", "postgres://migrator@db/db?sslmode=verify-full", true},
		{"production secure", "production", "postgres://migrator:private@db/db?sslmode=verify-full", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := MigrationURL(func(key string) string {
				if key == "APP_ENV" {
					return tc.environment
				}
				if key == "MIGRATION_DATABASE_URL" {
					return tc.raw
				}
				return ""
			})
			if (err != nil) != tc.invalid {
				t.Fatalf("invalid=%v error=%v", tc.invalid, err)
			}
			if err != nil && strings.Contains(err.Error(), "private") {
				t.Fatal("credential in migration error")
			}
		})
	}
}

func TestProductionDriverTrustCannotBeOverridden(t *testing.T) {
	secureDB := "postgres://app:private@db.example/db?sslmode=verify-full"
	secureRedis := "rediss://:private@cache.example:6379/0"
	for _, suffix := range []string{"&sslmode=disable", "&ssl=true", "&password=", "&host=other.example", "&sslmode=verify-full", "&sslmode=verify-ca", "&sslmode=require"} {
		t.Run("postgres "+suffix, func(t *testing.T) {
			values := map[string]string{"APP_ENV": "production", "DATABASE_URL": secureDB + suffix, "REDIS_URL": secureRedis, "MIGRATION_DATABASE_URL": secureDB + suffix, "AUTH_ISSUER": "https://issuer.example", "AUTH_AUDIENCE": "api", "AUTH_JWKS_FILE": "/run/auth/public.json"}
			getenv := func(key string) string { return values[key] }
			if _, err := Load(getenv); err == nil {
				t.Fatal("runtime accepted PostgreSQL trust override")
			}
			if _, err := MigrationURL(getenv); err == nil {
				t.Fatal("migrations accepted PostgreSQL trust override")
			}
		})
	}
	for _, suffix := range []string{"?skip_verify=true", "?skip_verify=false&skip_verify=true", "?password="} {
		t.Run("redis "+suffix, func(t *testing.T) {
			values := map[string]string{"APP_ENV": "production", "DATABASE_URL": secureDB, "REDIS_URL": secureRedis + suffix, "AUTH_ISSUER": "https://issuer.example", "AUTH_AUDIENCE": "api", "AUTH_JWKS_FILE": "/run/auth/public.json"}
			if _, err := Load(func(key string) string { return values[key] }); err == nil {
				t.Fatal("runtime accepted Redis trust override")
			}
		})
	}
}

// ER-03 (independent edge rehearsal): the API gave its running requests 10 s after SIGTERM whatever they were, and a paid AI creation
// holds its request for up to 70 s. Every restart then cost each running creation its answer and its whole reservation.
func TestShutdownTimeoutFollowsTheAIBuilder(t *testing.T) {
	base := map[string]string{"DATABASE_URL": "postgres://app:private@localhost/db?sslmode=disable", "REDIS_URL": "redis://:private@localhost:6379/0", "AUTH_ISSUER": "https://issuer.example", "AUTH_AUDIENCE": "api", "AUTH_JWKS_FILE": "/run/auth/public.json"}
	load := func(extra map[string]string) (Config, error) {
		env := map[string]string{}
		for k, v := range base {
			env[k] = v
		}
		for k, v := range extra {
			env[k] = v
		}
		return Load(func(k string) string { return env[k] })
	}
	for _, c := range []struct {
		name    string
		env     map[string]string
		want    time.Duration
		wantErr bool
	}{
		{"no AI builder", nil, 10 * time.Second, false},
		{"AI builder configured", map[string]string{"AI_PROVIDER_FILE": "/run/ai/provider.json"}, AIShutdownTimeout, false},
		{"explicit, no AI builder", map[string]string{"SHUTDOWN_TIMEOUT": "30s"}, 30 * time.Second, false},
		{"explicit overrides the AI default", map[string]string{"AI_PROVIDER_FILE": "/run/ai/provider.json", "SHUTDOWN_TIMEOUT": "2m"}, 2 * time.Minute, false},
		{"lower bound", map[string]string{"SHUTDOWN_TIMEOUT": "1s"}, time.Second, false},
		{"upper bound", map[string]string{"SHUTDOWN_TIMEOUT": "5m"}, 5 * time.Minute, false},
		{"below the lower bound", map[string]string{"SHUTDOWN_TIMEOUT": "999ms"}, 0, true},
		{"above the upper bound", map[string]string{"SHUTDOWN_TIMEOUT": "301s"}, 0, true},
		{"negative", map[string]string{"SHUTDOWN_TIMEOUT": "-5s"}, 0, true},
		{"not a duration", map[string]string{"SHUTDOWN_TIMEOUT": "soon"}, 0, true},
		{"a bare number", map[string]string{"SHUTDOWN_TIMEOUT": "30"}, 0, true},
	} {
		got, err := load(c.env)
		if (err != nil) != c.wantErr || !c.wantErr && got.ShutdownTimeout != c.want {
			t.Errorf("%s: shutdown timeout %v, error %v; want %v, error %v", c.name, got.ShutdownTimeout, err, c.want, c.wantErr)
		}
		if err != nil && strings.Contains(err.Error(), "soon") {
			t.Errorf("%s: the error echoes the value: %v", c.name, err)
		}
	}
	// A bare number is the usual way to write it and is refused; the message says what is needed (independent review of the follow-up, FU-08).
	if _, err := load(map[string]string{"SHUTDOWN_TIMEOUT": "30"}); err == nil || !strings.Contains(err.Error(), "with a unit") {
		t.Errorf("a bare number is refused without saying that a unit is needed: %v", err)
	}
	// The wait for an AI creation must be longer than one: provider wall clock (60 s) plus the result margin (10 s).
	if AIShutdownTimeout < 70*time.Second {
		t.Errorf("AIShutdownTimeout %v is shorter than a creation", AIShutdownTimeout)
	}
}
