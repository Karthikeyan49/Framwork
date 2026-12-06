package config

import (
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func m20ConfigValues() map[string]string {
	password := strings.Repeat("x", 24)
	database := url.URL{Scheme: "postgres", Host: "db.example", Path: "/framework", User: url.UserPassword("framework_app", password), RawQuery: "sslmode=verify-full"}
	cache := url.URL{Scheme: "rediss", Host: "cache.example", Path: "/0", User: url.UserPassword("cache", password)}
	events := cache
	events.User = url.UserPassword("event_worker", password)
	return map[string]string{
		"DATABASE_URL": database.String(), "REDIS_URL": cache.String(), "EVENT_REDIS_URL": events.String(),
		"AUTH_ISSUER": "https://issuer.example", "AUTH_AUDIENCE": "framework-api", "AUTH_JWKS_FILE": "/run/framework/jwks.json",
		"SERVICE_TOKEN_KEY_FILE": "/run/framework/service.key",
	}
}

func TestM20HostedWorkspaceConfiguration(t *testing.T) {
	for _, env := range []string{"development", "test", "production"} {
		for _, flag := range []string{"", "false", "true", "yes"} {
			for features := range 8 {
				t.Run(env+"/"+flag+"/"+strconv.Itoa(features), func(t *testing.T) {
					values := m20ConfigValues()
					values["APP_ENV"], values["HOSTED_WORKSPACES_ENABLED"] = env, flag
					keys := []string{"WORKFLOWS_ENABLED", "EVENTS_ENABLED", "COMMAND_BATCHES_ENABLED"}
					for i, key := range keys {
						if features&(1<<i) != 0 {
							values[key] = "true"
						}
					}
					c, err := Load(func(key string) string { return values[key] })
					switch {
					case flag == "yes" || flag == "true" && env != "production":
						if err == nil || !strings.HasPrefix(err.Error(), "HOSTED_WORKSPACES_ENABLED ") {
							t.Fatal("invalid profile did not fail at its configuration guard")
						}
					case env == "production" && flag != "true" && features != 0:
						if err == nil || !strings.Contains(err.Error(), "requires HOSTED_WORKSPACES_ENABLED in production") {
							t.Fatal("production feature lacked a profile refusal")
						}
					default:
						if err != nil || c.HostedWorkspaceProfile() != (flag == "true") || c.WorkflowsEnabled != (env != "production" || features&1 != 0) || c.EventsEnabled != (features&2 != 0) || c.CommandBatches != (features&4 != 0) {
							t.Fatalf("unexpected feature configuration: %v", err)
						}
					}
				})
			}
		}
	}
}

func TestM20ProductionGuards(t *testing.T) {
	for _, hosted := range []string{"false", "true"} {
		for _, tc := range []struct{ key, value, reason string }{
			{"AUTH_ISSUER", "http://issuer.example", "HTTPS issuer"},
			{"AUTH_JWKS_FILE", ".local/identity/jwks.json", "operator-managed public key set"},
			{"AUTH_AUDIENCE", "", "explicit authentication"},
			{"SERVICE_TOKEN_KEY_FILE", ".local/identity/service.key", "operator-managed service token key"},
			{"TOOL_ALLOW_INTERNAL", "true", "development/test network policies"},
			{"AI_PROVIDER_FILE", "/run/framework/scripted.json", "AI_PROVIDER_FILE is restricted"},
			{"DATABASE_URL", strings.Replace(m20ConfigValues()["DATABASE_URL"], "verify-full", "disable", 1), "sslmode=verify-full"},
			{"WORKER_DATABASE_URL", strings.Replace(m20ConfigValues()["DATABASE_URL"], "verify-full", "require", 1), "sslmode=verify-full"},
			{"DISPATCHER_DATABASE_URL", strings.Replace(m20ConfigValues()["DATABASE_URL"], "verify-full", "require", 1), "sslmode=verify-full"},
			{"REDIS_URL", strings.Replace(m20ConfigValues()["REDIS_URL"], "rediss", "redis", 1), "REDIS_URL requires verified TLS"},
			{"EVENT_REDIS_URL", strings.Replace(m20ConfigValues()["EVENT_REDIS_URL"], "rediss", "redis", 1), "EVENT_REDIS_URL requires verified TLS"},
			{"EVENT_REDIS_URL", m20ConfigValues()["EVENT_REDIS_URL"] + "?skip_verify=true", "dedicated unambiguous"},
			{"CORS_ORIGINS", "http://browser.example", "CORS origins require HTTPS"},
			{"OTEL_EXPORTER_OTLP_ENDPOINT", "http://telemetry.example", "telemetry requires HTTPS"},
		} {
			t.Run(hosted+"/"+tc.key+"/"+tc.reason, func(t *testing.T) {
				values := m20ConfigValues()
				values["APP_ENV"], values["HOSTED_WORKSPACES_ENABLED"] = "production", hosted
				values[tc.key] = tc.value
				if _, err := Load(func(key string) string { return values[key] }); err == nil || !strings.Contains(err.Error(), tc.reason) {
					t.Fatalf("production guard did not refuse for %q: %v", tc.reason, err)
				}
			})
		}
	}
	for _, key := range []string{"AUTH_JWKS_FILE", "SERVICE_TOKEN_KEY_FILE"} {
		values := m20ConfigValues()
		values["APP_ENV"], values["HOSTED_WORKSPACES_ENABLED"] = "production", "true"
		values[key] = `C:\Framework\.LOCAL\keys\key.json`
		if _, err := Load(func(key string) string { return values[key] }); err == nil || !strings.Contains(err.Error(), "operator-managed") {
			t.Fatalf("hosted %s accepted a development directory: %v", key, err)
		}
	}
}

func TestM20HostedEventProcessBinding(t *testing.T) {
	values := m20ConfigValues()
	values["APP_ENV"], values["HOSTED_WORKSPACES_ENABLED"], values["EVENTS_ENABLED"] = "production", "true", "true"
	c, err := Load(func(key string) string { return values[key] })
	if err != nil || c.EventBinding("framework-worker") != nil || c.EventBinding("framework-dispatcher") == nil {
		t.Fatal("hosted event process binding did not distinguish sender and receiver")
	}
	c.EventRedisURL = strings.Replace(c.EventRedisURL, "rediss", "redis", 1)
	if err := c.EventBinding("framework-worker"); err == nil || !strings.Contains(err.Error(), "verified TLS") {
		t.Fatalf("hosted event process accepted plaintext transport: %v", err)
	}
}
