// Package app is the composition root for API and worker entrypoints.
package app

import (
	"context"
	"crypto/x509"
	"errors"
	"flag"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/audit"
	"github.com/Karthikeyan49/Framwork/internal/compiler"
	"github.com/Karthikeyan49/Framwork/internal/config"
	"github.com/Karthikeyan49/Framwork/internal/events"
	"github.com/Karthikeyan49/Framwork/internal/identity"
	"github.com/Karthikeyan49/Framwork/internal/metadata"
	"github.com/Karthikeyan49/Framwork/internal/observability"
	"github.com/Karthikeyan49/Framwork/internal/platform/access"
	"github.com/Karthikeyan49/Framwork/internal/platform/cache"
	"github.com/Karthikeyan49/Framwork/internal/platform/httpserver"
	"github.com/Karthikeyan49/Framwork/internal/platform/jobs"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/platform/signin"
	"github.com/Karthikeyan49/Framwork/internal/platform/traffic"
	"github.com/Karthikeyan49/Framwork/internal/policy"
	"github.com/Karthikeyan49/Framwork/internal/runtime/data"
	"github.com/Karthikeyan49/Framwork/internal/runtime/workflow"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
	"github.com/Karthikeyan49/Framwork/internal/tools"
)

// newToolGateway composes the governed outbound gateway from operator paths.
// Secrets stay in files outside the database and metadata; the process proxy
// environment is ignored by the gateway itself.
func newToolGateway(c config.Config) (*tools.Gateway, error) {
	options := tools.GatewayOptions{AllowInternal: c.ToolAllowInternal}
	if c.ToolSecretsDir != "" {
		options.Secrets = tools.FileSecrets{Dir: c.ToolSecretsDir}
	}
	if c.ToolCAFile != "" {
		pem, err := os.ReadFile(c.ToolCAFile)
		if err != nil {
			return nil, errors.New("tool certificate authority unavailable")
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("tool certificate authority invalid")
		}
		options.RootCAs = pool
	}
	return tools.NewGateway(options)
}

// loadToolCatalog reads the operator-owned registry (ADR100). No path means no
// tools; an unreadable or invalid file stops startup rather than registering a
// partial catalog. Tenants, requests and metadata can never alter it.
func loadToolCatalog(c config.Config) (tools.Catalog, error) {
	if c.ToolCatalogFile == "" {
		return tools.EmptyCatalog(), nil
	}
	file, err := os.Open(c.ToolCatalogFile)
	if err != nil {
		return tools.Catalog{}, errors.New("tool catalog unavailable")
	}
	raw, err := io.ReadAll(io.LimitReader(file, tools.MaxCatalogBytes+1))
	_ = file.Close()
	if err != nil || len(raw) > tools.MaxCatalogBytes {
		return tools.Catalog{}, errors.New("tool catalog unavailable")
	}
	catalog, err := tools.LoadCatalog(raw)
	if err != nil {
		return tools.Catalog{}, errors.New("tool catalog invalid")
	}
	return catalog, nil
}

func Run(ctx context.Context, service string, c config.Config, logger *slog.Logger) error {
	return run(ctx, service, c, logger, false)
}

func run(ctx context.Context, service string, c config.Config, logger *slog.Logger, measureLoad bool) error {
	var serverTLS *httpserver.TLS
	if service == "framework-api" {
		var err error
		serverTLS, err = httpserver.LoadTLS(c.HTTPServerTLS, logger)
		if err != nil {
			return apiTLSConfigError{err}
		}
	}
	telemetry, err := observability.StartRegional(ctx, service, c.Environment, c.OTelEndpoint, observability.Residency{DeploymentRegion: c.DeploymentRegion, TelemetryRegion: c.TelemetryRegion}, logger)
	if err != nil {
		return errors.New("telemetry initialization failed")
	}
	defer func() {
		shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		telemetry.Shutdown(shutdown)
	}()
	databaseURL := c.DatabaseURL
	if service == "framework-worker" {
		if c.WorkerDatabaseURL == "" {
			return errors.New("dedicated worker database credential required")
		}
		databaseURL = c.WorkerDatabaseURL
	}
	if service == "framework-dispatcher" {
		if c.DispatcherDatabaseURL == "" {
			return errors.New("dedicated dispatcher database credential required")
		}
		databaseURL = c.DispatcherDatabaseURL
	}
	openDB := postgres.Open
	if measureLoad {
		openDB = postgres.OpenForLoad
	}
	db, err := openDB(databaseURL)
	if err != nil {
		return err
	}
	defer db.Close()
	hosted := c.HostedWorkspaceProfile()
	profile := "preview"
	if c.Environment == "production" {
		profile = "production"
	}
	var migrationProbe httpserver.Probe
	if hosted {
		profile = "hosted_workspaces"
		logger = logger.With("profile", profile, "workflows_enabled", c.WorkflowsEnabled, "events_enabled", c.EventsEnabled, "command_batches_enabled", c.CommandBatches)
		migrationProbe, err = hostedMigrationProbe(db)
		if err != nil {
			return err
		}
		if err := requireHostedReady(ctx, c, logger, "migrations", migrationProbe); err != nil {
			return err
		}
	}
	poolProfile := workerPoolProfileProbe(db, hosted)
	probeCtx, cancelProbe := context.WithTimeout(ctx, c.DependencyTimeout)
	poolErr := poolProfile(probeCtx)
	cancelProbe()
	// Preview API liveness is independent of PostgreSQL. Readiness still
	// checks the profile after a database outage.
	if poolErr != nil && (hosted || service != "framework-api" || errors.Is(poolErr, errWorkerPoolProfile)) {
		return poolErr
	}
	if service == "framework-worker" || service == "framework-dispatcher" {
		role := "framework_worker"
		if service == "framework-dispatcher" {
			role = "framework_dispatcher"
		}
		probe, cancel := context.WithTimeout(ctx, c.DependencyTimeout)
		err := jobs.CheckRole(probe, db, role)
		cancel()
		if err != nil {
			return errors.New("event role unavailable")
		}
		if !c.EventsEnabled && !c.WorkflowsEnabled {
			logger.Info("event delivery disabled", "service", service)
			<-ctx.Done()
			return nil
		}
		var wg sync.WaitGroup
		jobCtx, stopJobs := context.WithCancel(ctx)
		defer func() { stopJobs(); wg.Wait() }()
		var runWorkflow func()
		if service == "framework-dispatcher" && c.WorkflowsEnabled {
			var valid bool
			probe, cancel := context.WithTimeout(ctx, c.DependencyTimeout)
			err := db.QueryRowContext(probe, `SELECT has_function_privilege('control.claim_workflow(uuid)','EXECUTE') AND NOT EXISTS(SELECT 1 FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname='runtime' AND c.relname='records' AND has_table_privilege(c.oid,'SELECT'))`).Scan(&valid)
			cancel()
			if err != nil || !valid {
				return errors.New("workflow dispatch contract unavailable")
			}
			runWorkflow = func() {
				if hosted {
					logger.Info("workflow dispatch started", "service", service)
				}
				jobs.RunWorkflowDispatcher(jobCtx, db, logger)
			}
		}
		if service == "framework-worker" && c.WorkflowsEnabled {
			probe, cancel = context.WithTimeout(ctx, c.DependencyTimeout)
			err = workflow.Ready(probe, db, "framework_worker")
			if err == nil {
				err = (policy.RoleStore{}).Ready(probe, db, true)
			}
			if err == nil {
				err = (audit.Postgres{}).Ready(probe, db)
			}
			cancel()
			if err != nil {
				return errors.New("workflow storage contract unavailable")
			}
			store := access.WorkerWorkflowStore(policy.Runtime{Worker: true}, audit.Postgres{}, events.Postgres{}, func(ctx context.Context, q postgres.Executor, a tenant.Access) (identity.User, error) {
				var id string
				if e := q.QueryRowContext(ctx, `SELECT current_setting('app.job_id',true)`).Scan(&id); e != nil {
					return identity.User{}, e
				}
				return (identity.Store{}).ResolveWorker(ctx, q, id)
			})
			toolCatalog, e := loadToolCatalog(c)
			if e != nil {
				return e
			}
			store.ToolCatalog = toolCatalog
			if toolCatalog.Len() > 0 {
				gateway, e := newToolGateway(c)
				if e != nil {
					return e
				}
				store.Tools = gateway
			}
			runWorkflow = func() {
				logger.Info("workflow execution started", "mode", profile, "tools", toolCatalog.Len())
				(workflow.Worker{DB: db, Store: store}).Run(jobCtx, logger)
			}
		}
		if !c.EventsEnabled {
			if runWorkflow != nil {
				runWorkflow()
			}
			logger.Info("workflow execution stopped")
			return nil
		}
		if (c.Environment == "production" && !hosted) || c.EventRedisURL == "" {
			return errors.New("event delivery configuration unavailable")
		}
		if err := c.EventBinding(service); err != nil {
			return err
		}
		probe, cancel = context.WithTimeout(ctx, c.DependencyTimeout)
		err = events.Ready(probe, db, role)
		if err == nil && service == "framework-worker" {
			err = (policy.RoleStore{}).Ready(probe, db, true)
		}
		if err == nil && service == "framework-worker" {
			err = (audit.Postgres{}).Ready(probe, db)
		}
		cancel()
		if err != nil {
			return errors.New("event storage contract unavailable")
		}
		var principal string
		if err = db.QueryRowContext(ctx, `SELECT session_user`).Scan(&principal); err != nil {
			return errors.New("event audience unavailable")
		}
		broker, err := events.OpenRedis(c.EventRedisURL, principal)
		if err != nil {
			return err
		}
		defer broker.Close()
		probe, cancel = context.WithTimeout(ctx, c.DependencyTimeout)
		err = broker.Ping(probe)
		cancel()
		if err != nil {
			return errors.New("event transport unavailable")
		}
		if runWorkflow != nil {
			wg.Go(runWorkflow)
		}
		logger.Info("event delivery started", "service", service, "mode", profile)
		if service == "framework-dispatcher" {
			events.RunDispatcher(ctx, events.Dispatcher{DB: db, Transport: broker}, logger)
		} else {
			events.RunConsumer(ctx, events.Consumer{DB: db, Policy: policy.Runtime{Worker: true}, Audit: audit.Postgres{}}, broker, logger)
		}
		logger.Info("event delivery stopped", "service", service)
		return nil
	}
	redis, err := cache.Open(c.RedisURL)
	if err != nil {
		return err
	}
	defer redis.Close()
	keyPath := c.AuthJWKSFile
	if hosted {
		keyPath, err = hostedKeyPath(keyPath)
		if err != nil {
			return err
		}
	}
	keyFile, err := os.Open(keyPath)
	if err != nil {
		return errors.New("authentication key set unavailable")
	}
	keys, err := io.ReadAll(io.LimitReader(keyFile, 65537))
	_ = keyFile.Close()
	if err != nil {
		return errors.New("authentication key set unavailable")
	}
	auth, err := identity.NewVerifierWithClockSkew(c.AuthIssuer, c.AuthAudience, keys, c.AuthClockSkew)
	if err != nil {
		return err
	}
	var serviceTokens *identity.ServiceTokens
	if c.ServiceTokenKeyFile != "" {
		keyPath := c.ServiceTokenKeyFile
		if hosted {
			keyPath, err = hostedKeyPath(keyPath)
			if err != nil {
				return err
			}
		}
		serviceTokens, err = loadServiceTokens(keyPath, c.AuthClockSkew)
		if err != nil {
			return err
		}
	}
	registry, err := metadata.NewRegistry()
	if err != nil {
		return errors.New("metadata schema initialization failed")
	}
	concurrency := c.APIConcurrency
	if concurrency == 0 {
		concurrency = 4 // Preserve programmatic zero-valued configuration.
	}
	if concurrency < 1 || concurrency > 10 {
		return errors.New("API database concurrency is outside supported bounds")
	}
	admission, err := postgres.NewAdmission(concurrency, 128)
	if err != nil {
		return err
	}
	requestLimits := c.APIRequestLimits
	if requestLimits == (traffic.Limits{}) {
		requestLimits = traffic.DefaultLimits()
	}
	trafficGate, err := traffic.New(requestLimits, nil)
	if err != nil {
		return err
	}
	toolCatalog, err := loadToolCatalog(c)
	if err != nil {
		return err
	}
	platformCatalog := compiler.PlatformCatalog()
	platformCatalog.ToolCatalog = toolCatalog
	aiConfig, aiProbe, err := newAI(c, registry, db, logger)
	if err != nil {
		return err
	}
	accessAPI := access.API{CompilerCatalog: &platformCatalog, ToolCatalog: toolCatalog, DB: db, Admission: admission, Traffic: trafficGate, Auth: auth, ServiceTokens: serviceTokens, Policy: policy.Native{}, PolicyLoader: (policy.RoleStore{}).Load, Audit: audit.Postgres{}, Registry: registry, AI: aiConfig}
	var signIn signin.API
	var signInStore *cache.Client
	if c.OIDC != nil {
		signInStore, err = cache.Open(c.SignInRedisURL)
		if err != nil {
			return errors.New("sign-in storage unavailable")
		}
		defer signInStore.Close()
		signIn.Login, err = identity.NewBrowserLogin(*c.OIDC, auth, signInStore)
		if err != nil {
			return errors.New("sign-in configuration unavailable")
		}
		defer signIn.Login.Close()
	}
	identityProbe := func(ctx context.Context) error {
		if err := (identity.Store{}).Ready(ctx, db); err != nil {
			return err
		}
		if serviceTokens != nil {
			return serviceTokens.Ready(ctx, db)
		}
		return nil
	}
	probes := map[string]httpserver.Probe{"postgres": func(ctx context.Context) error { return postgres.Ping(ctx, db) }, "redis": redis.Ping, "workflows": func(ctx context.Context) error {
		if !c.WorkflowsEnabled {
			return nil
		}
		return workflow.Ready(ctx, db, "framework_app")
	}, "signin": func(ctx context.Context) error {
		if signInStore == nil {
			return nil
		}
		return signInStore.ReadyLoginFlows(ctx)
	}, "policy": func(ctx context.Context) error { return (policy.RoleStore{}).Ready(ctx, db, false) }, "events": func(ctx context.Context) error { return events.Ready(ctx, db, "framework_app") }, "identity": identityProbe, "tenant": func(ctx context.Context) error { return (tenant.Store{}).Ready(ctx, db) }, "audit": func(ctx context.Context) error { return (audit.Postgres{}).Ready(ctx, db) }, "data": func(ctx context.Context) error { return (data.Store{}).Ready(ctx, db) }, "metadata": func(ctx context.Context) error { return registry.Ready(ctx, db) }, "ai": aiProbe}
	probes["worker_pools"] = poolProfile
	if hosted {
		probes["migrations"] = migrationProbe
		// Live record writes always emit durable event intent and envelopes.
		// EVENTS_ENABLED controls delivery, including the worker's broker checks.
		required := []string{"postgres", "policy", "audit", "events"}
		if c.WorkflowsEnabled {
			required = append(required, "workflows")
		}
		for _, name := range required {
			if err := requireHostedReady(ctx, c, logger, name, probes[name]); err != nil {
				return err
			}
		}
	}
	options := httpserver.Options{Logger: logger, Origins: c.CORSOrigins, ProbeTimeout: c.DependencyTimeout, Probes: probes}
	if !hosted {
		profileCtx, stopProfile := context.WithCancel(ctx)
		defer stopProfile()
		options.ApplicationReady = watchWorkerPoolProfile(profileCtx, c.DependencyTimeout, poolProfile, poolErr == nil)
	}
	handler := apiHandler(c, accessAPI, signIn, options)
	if measureLoad {
		handler = measureLoadRequests(handler, db)
	}
	server := httpserver.New(c.HTTPAddr, handler)
	listener, err := net.Listen("tcp", c.HTTPAddr)
	if err != nil {
		return errors.New("HTTP listener could not start")
	}
	result := make(chan error, 1)
	go func() { result <- serverTLS.Serve(server, listener) }()
	logger.Info("API started", "service", service, "environment", c.Environment, "address", listener.Addr().String())
	select {
	case err := <-result:
		if !errors.Is(err, http.ErrServerClosed) {
			return errors.New("HTTP server stopped unexpectedly")
		}
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), c.ShutdownTimeout)
		defer cancel()
		if server.Shutdown(shutdown) != nil {
			_ = server.Close()
			return errors.New("HTTP graceful shutdown timed out")
		}
		if err := <-result; !errors.Is(err, http.ErrServerClosed) {
			return errors.New("HTTP shutdown failed")
		}
	}
	logger.Info("API stopped")
	return nil
}

func apiHandler(c config.Config, api access.API, signIn signin.API, options httpserver.Options) http.Handler {
	api.PreviewEnabled = c.Environment == "development" || c.Environment == "test"
	api.HostedWorkspaces = c.HostedWorkspaceProfile()
	api.WorkflowsEnabled = c.WorkflowsEnabled
	api.CommandBatches, api.BatchMaxSteps, api.BatchMaxBytes = c.CommandBatches, c.CommandBatchMaxSteps, c.CommandBatchMaxBytes
	signIn.Development = c.Environment != "production"
	options.Register = func(mux *http.ServeMux) { api.Register(mux); signIn.Register(mux) }
	options.AllowPOST = func(path string) bool { return api.AcceptsPOST(path) || signIn.AcceptsPOST(path) }
	options.POSTBodyLimit = access.POSTBodyLimit
	return httpserver.Handler(options)
}

func Main(ctx context.Context, service string) int {
	c, err := config.Load(os.Getenv)
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: c.LogLevel})).With("service", service)
	if service == "framework-api" {
		if flagsErr := parseAPITLSFlags(&c.HTTPServerTLS, os.Args[1:], os.Stdout); errors.Is(flagsErr, flag.ErrHelp) {
			return 0
		} else if flagsErr != nil {
			logger.Error("configuration invalid", "error", flagsErr.Error())
			return 1
		}
	}
	if err != nil {
		logger.Error("configuration invalid", "error", err.Error())
		return 1
	}
	if refuseOperatorCredentials(os.Getenv, logger) {
		return 1
	}
	if err := Run(ctx, service, c, logger); err != nil {
		var tlsErr apiTLSConfigError
		if errors.As(err, &tlsErr) {
			logger.Error("configuration invalid", "error", tlsErr.Error())
		} else {
			logger.Error("service failed; inspect configuration and dependency status")
		}
		return 1
	}
	return 0
}

// loadServiceTokens reads the ADR070 deployment key. The value is never logged.
func loadServiceTokens(path string, skew time.Duration) (*identity.ServiceTokens, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, errors.New("service token key unavailable")
	}
	raw, err := io.ReadAll(io.LimitReader(file, 257))
	_ = file.Close()
	if err != nil {
		return nil, errors.New("service token key unavailable")
	}
	return identity.NewServiceTokens(raw, skew)
}
