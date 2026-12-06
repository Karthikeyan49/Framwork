// Package config validates process configuration without logging credential values.
package config

import (
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/identity"
	"github.com/Karthikeyan49/Framwork/internal/platform/httpserver"
	"github.com/Karthikeyan49/Framwork/internal/platform/traffic"

	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
)

var brokerUserPattern = regexp.MustCompile(`^event_[a-z][a-z0-9_]{0,62}$`)

type Config struct {
	Environment           string
	HostedWorkspaces      bool
	HTTPAddr              string
	HTTPServerTLS         httpserver.TLSOptions
	APIConcurrency        int
	APIRequestLimits      traffic.Limits
	CommandBatches        bool
	CommandBatchMaxSteps  int
	CommandBatchMaxBytes  int
	DatabaseURL           string
	WorkerDatabaseURL     string
	DispatcherDatabaseURL string
	EventsEnabled         bool
	WorkflowsEnabled      bool
	EventRedisURL         string
	RedisURL              string
	CORSOrigins           []string
	OTelEndpoint          string
	LogLevel              slog.Level
	DependencyTimeout     time.Duration
	ShutdownTimeout       time.Duration
	AuthIssuer            string
	AuthAudience          string
	AuthJWKSFile          string
	AuthClockSkew         time.Duration
	OIDC                  *identity.Provider
	SignInRedisURL        string
	// Trusted M10 tool registry configuration; values are paths, never secrets.
	ToolCatalogFile   string
	ToolSecretsDir    string
	ToolCAFile        string
	ToolAllowInternal bool
	// AIProviderFile names an ai-provider-v1 file (ADR104); empty leaves the AI
	// builder unconfigured (its routes answer 503). A path, never a secret.
	AIProviderFile string
	// ServiceTokenKeyFile names a file holding the API replicas' 32-byte
	// base64url service token key (ADR070). Empty leaves service principals off.
	ServiceTokenKeyFile string
	// DeploymentRegion and TelemetryRegion are region labels (ADR073). When the deployment
	// declares a region, OTLP export requires the collector to declare the same region.
	// Both empty keeps the previous behaviour.
	DeploymentRegion string
	TelemetryRegion  string
}

var regionPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,31}$`)

func (c Config) HostedWorkspaceProfile() bool {
	return c.Environment == "production" && c.HostedWorkspaces
}

// LocalDevelopmentPath recognizes the development key directory on either OS.
func LocalDevelopmentPath(path string) bool {
	for _, part := range strings.Split(strings.ReplaceAll(path, `\`, "/"), "/") {
		if strings.EqualFold(part, ".local") {
			return true
		}
	}
	return false
}

// AIShutdownTimeout is how long a stopping API waits for its running requests when the AI builder is configured: the 70 s a creation can
// hold its request, and ten seconds more. Without the AI builder the wait is ten seconds. SHUTDOWN_TIMEOUT overrides both, and the
// termination grace of the orchestrator must be longer than the value in force.
const AIShutdownTimeout = 80 * time.Second

func Load(getenv func(string) string) (Config, error) {
	c := Config{Environment: value(getenv, "APP_ENV", "development"), HTTPAddr: value(getenv, "HTTP_ADDR", "127.0.0.1:8080"), DatabaseURL: getenv("DATABASE_URL"), WorkerDatabaseURL: getenv("WORKER_DATABASE_URL"), RedisURL: getenv("REDIS_URL"), OTelEndpoint: getenv("OTEL_EXPORTER_OTLP_ENDPOINT"), DependencyTimeout: 2 * time.Second, ShutdownTimeout: 10 * time.Second}
	c.HTTPServerTLS = httpserver.TLSOptions{
		CertFile:     getenv("HTTP_TLS_CERT_FILE"),
		KeyFile:      getenv("HTTP_TLS_KEY_FILE"),
		ClientCAFile: getenv("HTTP_TLS_CLIENT_CA_FILE"),
		MinVersion:   getenv("HTTP_TLS_MIN_VERSION"),
	}
	var concurrencyErr error
	c.APIConcurrency, concurrencyErr = strconv.Atoi(value(getenv, "API_DB_CONCURRENCY", "4"))
	if concurrencyErr != nil || c.APIConcurrency < 1 || c.APIConcurrency > 10 {
		return c, fmt.Errorf("API_DB_CONCURRENCY must be an integer from 1 to 10")
	}
	if err := loadTraffic(getenv, &c); err != nil {
		return c, err
	}
	switch getenv("HOSTED_WORKSPACES_ENABLED") {
	case "", "false":
	case "true":
		c.HostedWorkspaces = true
		if !c.HostedWorkspaceProfile() {
			return c, fmt.Errorf("HOSTED_WORKSPACES_ENABLED requires APP_ENV=production")
		}
	default:
		return c, fmt.Errorf("HOSTED_WORKSPACES_ENABLED must be true or false")
	}
	switch getenv("COMMAND_BATCHES_ENABLED") {
	case "", "false":
	case "true":
		c.CommandBatches = true
	default:
		return c, fmt.Errorf("COMMAND_BATCHES_ENABLED must be true or false")
	}
	if c.CommandBatches && c.Environment == "production" && !c.HostedWorkspaceProfile() {
		return c, fmt.Errorf("COMMAND_BATCHES_ENABLED requires HOSTED_WORKSPACES_ENABLED in production")
	}
	c.CommandBatchMaxSteps, concurrencyErr = strconv.Atoi(value(getenv, "COMMAND_BATCH_MAX_STEPS", "50000"))
	if concurrencyErr != nil || c.CommandBatchMaxSteps < 1 || c.CommandBatchMaxSteps > 50000 {
		return c, fmt.Errorf("COMMAND_BATCH_MAX_STEPS must be an integer from 1 to 50000")
	}
	c.CommandBatchMaxBytes, concurrencyErr = strconv.Atoi(value(getenv, "COMMAND_BATCH_MAX_BYTES", "8388608"))
	if concurrencyErr != nil || c.CommandBatchMaxBytes < 1024 || c.CommandBatchMaxBytes > 16777216 {
		return c, fmt.Errorf("COMMAND_BATCH_MAX_BYTES must be an integer from 1024 to 16777216")
	}
	c.DispatcherDatabaseURL = getenv("DISPATCHER_DATABASE_URL")
	c.EventRedisURL = getenv("EVENT_REDIS_URL")
	switch getenv("WORKFLOWS_ENABLED") {
	case "":
		c.WorkflowsEnabled = c.Environment == "development" || c.Environment == "test"
	case "false":
	case "true":
		c.WorkflowsEnabled = true
	default:
		return c, fmt.Errorf("WORKFLOWS_ENABLED must be true or false")
	}
	if c.WorkflowsEnabled && c.Environment == "production" && !c.HostedWorkspaceProfile() {
		return c, fmt.Errorf("WORKFLOWS_ENABLED requires HOSTED_WORKSPACES_ENABLED in production")
	}
	switch getenv("EVENTS_ENABLED") {
	case "", "false":
	case "true":
		c.EventsEnabled = true
	default:
		return c, fmt.Errorf("EVENTS_ENABLED must be true or false")
	}
	if c.EventsEnabled && c.Environment == "production" && !c.HostedWorkspaceProfile() {
		return c, fmt.Errorf("EVENTS_ENABLED requires HOSTED_WORKSPACES_ENABLED in production")
	}
	if c.EventRedisURL != "" {
		if err := c.validateEventRedis(); err != nil {
			return c, err
		}
	}
	switch c.Environment {
	case "development", "test", "production":
	default:
		return c, fmt.Errorf("APP_ENV must be development, test, or production")
	}
	c.ToolCatalogFile, c.ToolSecretsDir, c.ToolCAFile = getenv("TOOL_CATALOG_FILE"), getenv("TOOL_SECRETS_DIR"), getenv("TOOL_CA_FILE")
	switch getenv("TOOL_ALLOW_INTERNAL") {
	case "", "false":
	case "true":
		c.ToolAllowInternal = true
	default:
		return c, fmt.Errorf("TOOL_ALLOW_INTERNAL must be true or false")
	}
	if c.ToolAllowInternal && c.Environment == "production" {
		return c, fmt.Errorf("TOOL_ALLOW_INTERNAL is restricted to development/test network policies")
	}
	for _, p := range []string{c.ToolCatalogFile, c.ToolSecretsDir, c.ToolCAFile} {
		if p != "" && (len(p) > 4096 || strings.ContainsRune(p, 0)) {
			return c, fmt.Errorf("tool configuration paths are invalid")
		}
	}
	if c.AIProviderFile = getenv("AI_PROVIDER_FILE"); c.AIProviderFile != "" {
		if len(c.AIProviderFile) > 4096 || strings.ContainsRune(c.AIProviderFile, 0) {
			return c, fmt.Errorf("AI_PROVIDER_FILE is invalid")
		}
		if c.Environment == "production" {
			return c, fmt.Errorf("AI_PROVIDER_FILE is restricted to development/test: the AI builder is a preview capability")
		}
		// A creation holds its request up to 70 s (60 s of provider wall clock and the 10 s margin of the result exchange, ADR104 A5):
		// a stop that waits 10 s abandons every paid phase in flight and the sweep charges each one its whole reservation
		// (independent edge rehearsal ER-03).
		c.ShutdownTimeout = AIShutdownTimeout
	}
	if raw := getenv("SHUTDOWN_TIMEOUT"); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d < time.Second || d > 5*time.Minute {
			return c, fmt.Errorf("SHUTDOWN_TIMEOUT must be a duration with a unit (for example 30s) from 1s to 5m")
		}
		c.ShutdownTimeout = d
	}
	if c.ServiceTokenKeyFile = getenv("SERVICE_TOKEN_KEY_FILE"); c.ServiceTokenKeyFile != "" {
		if len(c.ServiceTokenKeyFile) > 4096 || strings.ContainsRune(c.ServiceTokenKeyFile, 0) {
			return c, fmt.Errorf("SERVICE_TOKEN_KEY_FILE is invalid")
		}
		if c.Environment == "production" && (strings.Contains(c.ServiceTokenKeyFile, ".local/") || c.HostedWorkspaceProfile() && LocalDevelopmentPath(c.ServiceTokenKeyFile)) {
			return c, fmt.Errorf("production requires an operator-managed service token key")
		}
	}
	c.DeploymentRegion, c.TelemetryRegion = getenv("DEPLOYMENT_REGION"), getenv("TELEMETRY_REGION")
	if (c.DeploymentRegion != "" && !regionPattern.MatchString(c.DeploymentRegion)) || (c.TelemetryRegion != "" && !regionPattern.MatchString(c.TelemetryRegion)) {
		return c, fmt.Errorf("DEPLOYMENT_REGION and TELEMETRY_REGION must be lower-case region labels")
	}
	if c.TelemetryRegion != "" && c.DeploymentRegion == "" {
		return c, fmt.Errorf("TELEMETRY_REGION requires DEPLOYMENT_REGION")
	}
	c.AuthIssuer = getenv("AUTH_ISSUER")
	c.AuthAudience = getenv("AUTH_AUDIENCE")
	c.AuthJWKSFile = getenv("AUTH_JWKS_FILE")
	if c.Environment != "production" && c.AuthIssuer == "" && c.AuthAudience == "" && c.AuthJWKSFile == "" {
		c.AuthIssuer = "http://localhost:8080/dev-issuer"
		c.AuthAudience = "framework-api"
		c.AuthJWKSFile = ".local/identity/jwks.json"
	}
	issuer, authErr := url.Parse(c.AuthIssuer)
	if authErr != nil || issuer.Hostname() == "" || issuer.User != nil || issuer.RawQuery != "" || issuer.Fragment != "" || (issuer.Scheme != "http" && issuer.Scheme != "https") || c.AuthAudience == "" || len(c.AuthAudience) > 200 || c.AuthJWKSFile == "" {
		return c, fmt.Errorf("AUTH_ISSUER, AUTH_AUDIENCE and AUTH_JWKS_FILE require a valid explicit authentication configuration")
	}
	if c.Environment == "production" && (issuer.Scheme != "https" || strings.Contains(c.AuthJWKSFile, ".local/identity") || c.HostedWorkspaceProfile() && LocalDevelopmentPath(c.AuthJWKSFile)) {
		return c, fmt.Errorf("production requires an HTTPS issuer and an operator-managed public key set")
	}
	if _, _, err := net.SplitHostPort(c.HTTPAddr); err != nil {
		return c, fmt.Errorf("HTTP_ADDR must be host:port")
	}
	if err := c.LogLevel.UnmarshalText([]byte(value(getenv, "LOG_LEVEL", "info"))); err != nil {
		return c, fmt.Errorf("LOG_LEVEL is invalid")
	}
	connections := []struct {
		name, raw string
		schemes   []string
	}{{"DATABASE_URL", c.DatabaseURL, []string{"postgres", "postgresql"}}, {"REDIS_URL", c.RedisURL, []string{"redis", "rediss"}}}
	if c.WorkerDatabaseURL != "" {
		connections = append(connections, struct {
			name, raw string
			schemes   []string
		}{"WORKER_DATABASE_URL", c.WorkerDatabaseURL, []string{"postgres", "postgresql"}})
	}
	if raw := getenv("DISPATCHER_DATABASE_URL"); raw != "" {
		connections = append(connections, struct {
			name, raw string
			schemes   []string
		}{"DISPATCHER_DATABASE_URL", raw, []string{"postgres", "postgresql"}})
	}
	for _, entry := range connections {
		u, err := url.Parse(entry.raw)
		if err != nil || u.Hostname() == "" || !contains(entry.schemes, u.Scheme) {
			return c, fmt.Errorf("%s must be a valid connection URL", entry.name)
		}
		if c.Environment == "production" {
			if u.User == nil {
				return c, fmt.Errorf("%s requires credentials in production", entry.name)
			}
			pass, ok := u.User.Password()
			if !ok || strings.TrimSpace(pass) == "" {
				return c, fmt.Errorf("%s requires credentials in production", entry.name)
			}
			if entry.name != "REDIS_URL" {
				if err := verifyPostgres(entry.raw, u); err != nil {
					return c, fmt.Errorf("DATABASE_URL %s", err)
				}
			}
			if entry.name == "REDIS_URL" {
				options, err := redis.ParseURL(entry.raw)
				if err != nil || u.Scheme != "rediss" || options.TLSConfig == nil || options.TLSConfig.InsecureSkipVerify || options.Password != pass {
					return c, fmt.Errorf("REDIS_URL requires verified TLS and unambiguous credentials in production")
				}
			}
		}
	}
	for _, raw := range strings.Split(getenv("CORS_ORIGINS"), ",") {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" || strings.Contains(raw, "*") {
			return c, fmt.Errorf("CORS_ORIGINS must contain exact origins")
		}
		if c.Environment == "production" && u.Scheme != "https" {
			return c, fmt.Errorf("production CORS origins require HTTPS")
		}
		c.CORSOrigins = append(c.CORSOrigins, raw)
	}
	if c.OTelEndpoint != "" {
		u, err := url.Parse(c.OTelEndpoint)
		if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" || (u.Scheme != "http" && u.Scheme != "https") {
			return c, fmt.Errorf("OTEL_EXPORTER_OTLP_ENDPOINT must be an HTTP(S) origin")
		}
		if c.Environment == "production" && u.Scheme != "https" {
			return c, fmt.Errorf("production telemetry requires HTTPS")
		}
	}
	if err := loadLogin(getenv, &c); err != nil {
		return c, err
	}
	return c, nil
}

func value(getenv func(string) string, key, fallback string) string {
	if s := getenv(key); s != "" {
		return s
	}
	return fallback
}

// EventBinding verifies a process-specific sender/receiver identity before it
// can consume delivery attempts. A successful Redis PING is not that proof.
func (c Config) EventBinding(service string) error {
	if c.HostedWorkspaceProfile() {
		if err := c.validateEventRedis(); err != nil {
			return err
		}
	}
	u, err := url.Parse(c.EventRedisURL)
	expected := "event_worker"
	if service == "framework-dispatcher" {
		expected = "event_dispatcher"
	} else if service != "framework-worker" {
		return fmt.Errorf("unknown event process")
	} else if c.WorkerDatabaseURL != "" {
		binding, err := pgx.ParseConfig(c.WorkerDatabaseURL)
		if err != nil {
			return fmt.Errorf("worker audience binding required")
		}
		if contains([]string{"operator", "dispatcher", "worker"}, binding.User) {
			return fmt.Errorf("reserved worker audience name")
		}
		if binding.User != "framework_worker" {
			expected = "event_" + binding.User
		}
	}
	if err != nil || u.User == nil || u.User.Username() != expected {
		return fmt.Errorf("dedicated event process binding required")
	}
	return nil
}

func (c Config) validateEventRedis() error {
	options, err := redis.ParseURL(c.EventRedisURL)
	u, urlErr := url.Parse(c.EventRedisURL)
	if err != nil || urlErr != nil || u.Hostname() == "" || u.User == nil || u.RawQuery != "" || u.Fragment != "" || options.Password == "" || !brokerUserPattern.MatchString(options.Username) || options.Username == "event_operator" || (u.Scheme != "redis" && u.Scheme != "rediss") {
		return fmt.Errorf("EVENT_REDIS_URL requires a dedicated unambiguous sender/receiver binding")
	}
	if c.Environment == "production" && (options.TLSConfig == nil || options.TLSConfig.InsecureSkipVerify) {
		return fmt.Errorf("EVENT_REDIS_URL requires verified TLS in production")
	}
	return nil
}
func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// MigrationURL uses a separate credential binding and the same production trust
// rules as runtime connections. Migration privileges are never a runtime fallback.
func MigrationURL(getenv func(string) string) (string, error) {
	raw := getenv("MIGRATION_DATABASE_URL")
	if raw == "" {
		return "", fmt.Errorf("MIGRATION_DATABASE_URL is required; never use the app role for migrations")
	}
	environment := value(getenv, "APP_ENV", "development")
	if !contains([]string{"development", "test", "production"}, environment) {
		return "", fmt.Errorf("APP_ENV must be development, test, or production")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || !contains([]string{"postgres", "postgresql"}, u.Scheme) {
		return "", fmt.Errorf("MIGRATION_DATABASE_URL must be a valid PostgreSQL URL")
	}
	if environment == "production" {
		if u.User == nil {
			return "", fmt.Errorf("MIGRATION_DATABASE_URL requires credentials in production")
		}
		password, ok := u.User.Password()
		if !ok || strings.TrimSpace(password) == "" {
			return "", fmt.Errorf("MIGRATION_DATABASE_URL requires credentials in production")
		}
		if err := verifyPostgres(raw, u); err != nil {
			return "", fmt.Errorf("MIGRATION_DATABASE_URL %s", err)
		}
	}
	return raw, nil
}

// Check the actual driver configuration, not only net/url's first query value.
// pgx uses last-value/alias semantics and may inherit libpq environment settings.
func verifyPostgres(raw string, u *url.URL) error {
	failure := fmt.Errorf("requires sslmode=verify-full, verified TLS, and unambiguous connection options in production")
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil || query.Get("sslmode") != "verify-full" {
		return failure
	}
	for _, values := range query {
		if len(values) != 1 {
			return failure
		}
	}
	for _, key := range []string{"ssl", "host", "hostaddr", "port", "user", "password", "dbname", "database", "service", "servicefile", "passfile"} {
		if _, exists := query[key]; exists {
			return failure
		}
	}
	parsed, err := pgx.ParseConfig(raw)
	if err != nil || parsed.TLSConfig == nil || parsed.TLSConfig.InsecureSkipVerify || parsed.TLSConfig.ServerName != parsed.Host {
		return failure
	}
	password, _ := u.User.Password()
	if parsed.Host != u.Hostname() || parsed.User != u.User.Username() || parsed.Password != password {
		return failure
	}
	for _, fallback := range parsed.Fallbacks {
		if fallback.TLSConfig == nil || fallback.TLSConfig.InsecureSkipVerify || fallback.TLSConfig.ServerName != fallback.Host {
			return failure
		}
	}
	return nil
}
