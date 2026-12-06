//go:build integration

package integration

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Karthikeyan49/Framwork/fwclient"
	"github.com/Karthikeyan49/Framwork/internal/audit"
	"github.com/Karthikeyan49/Framwork/internal/config"
	"github.com/Karthikeyan49/Framwork/internal/platform/app"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/policy"
	"github.com/Karthikeyan49/Framwork/internal/runtime/data"
)

func m20Config(t *testing.T, f *iamFixture) config.Config {
	t.Helper()
	jwks, err := json.Marshal(map[string]any{"keys": []map[string]string{{
		"kty": "RSA", "kid": "test", "alg": "RS256", "use": "sig",
		"n": base64.RawURLEncoding.EncodeToString(f.key.N.Bytes()), "e": "AQAB",
	}}})
	if err != nil {
		t.Fatal("encode fixture JWKS")
	}
	path := filepath.Join(t.TempDir(), "jwks.json")
	if os.WriteFile(path, jwks, 0600) != nil {
		t.Fatal("write fixture JWKS")
	}
	values := map[string]string{
		"APP_ENV": "production", "HOSTED_WORKSPACES_ENABLED": "true", "WORKFLOWS_ENABLED": "true", "EVENTS_ENABLED": "true", "COMMAND_BATCHES_ENABLED": "true",
		"AUTH_ISSUER": "https://test-issuer.example", "AUTH_AUDIENCE": "test-api", "AUTH_JWKS_FILE": path,
		"DATABASE_URL": os.Getenv("DATABASE_URL"), "WORKER_DATABASE_URL": os.Getenv("WORKER_DATABASE_URL"),
		"DISPATCHER_DATABASE_URL": os.Getenv("DISPATCHER_DATABASE_URL"), "REDIS_URL": os.Getenv("REDIS_URL"),
	}
	load := func(key string) string { return values[key] }
	c, err := config.Load(load)
	if err == nil {
		return c
	}
	// The owned m8Database fixture checks the effective local PostgreSQL targets.
	// Its standard Compose profile has plaintext dependencies. Test app.Run's
	// production wiring there and exercise strict config.Load in the unit suite.
	redisURL, parseErr := url.Parse(values["REDIS_URL"])
	if parseErr != nil || (redisURL.Hostname() != "127.0.0.1" && redisURL.Hostname() != "localhost" && redisURL.Hostname() != "::1") {
		t.Fatal("M20 fallback requires an owned local cache fixture")
	}
	localPostgres := strings.Contains(err.Error(), "sslmode=verify-full")
	localRedis := redisURL.Scheme == "redis" && err.Error() == "REDIS_URL requires verified TLS and unambiguous credentials in production"
	if !localPostgres && !localRedis {
		t.Fatalf("production fixture configuration failed: %v", err)
	}
	t.Log("standard local dependencies: using production app wiring with fixture DB/cache bindings")
	values["APP_ENV"], values["HOSTED_WORKSPACES_ENABLED"] = "test", "false"
	c, err = config.Load(load)
	if err != nil {
		t.Fatalf("local fixture configuration failed: %v", err)
	}
	c.Environment, c.HostedWorkspaces = "production", true
	return c
}

func m20API(t *testing.T, c config.Config) http.Handler {
	t.Helper()
	c.HTTPAddr = "127.0.0.1:0"
	address := make(chan string, 1)
	logger := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{
		ReplaceAttr: func(groups []string, attr slog.Attr) slog.Attr {
			// app.Run reports the address after opening its listener.
			if len(groups) == 0 && attr.Key == "address" {
				select {
				case address <- attr.Value.String():
				default:
				}
			}
			return attr
		},
	}))
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	var runErr error
	go func() {
		runErr = app.Run(ctx, "framework-api", c, logger)
		close(stopped)
	}()
	transport := &http.Transport{DialContext: (&net.Dialer{Timeout: time.Second}).DialContext, ResponseHeaderTimeout: 5 * time.Second}
	t.Cleanup(func() {
		cancel()
		transport.CloseIdleConnections()
		select {
		case <-stopped:
			if runErr != nil {
				t.Errorf("hosted API exited: %v", runErr)
			}
		case <-time.After(12 * time.Second):
			t.Error("hosted API did not shut down")
		}
	})
	base := url.URL{Scheme: "http"}
	select {
	case base.Host = <-address:
	case <-stopped:
		t.Fatalf("hosted API failed startup: %v", runErr)
	case <-time.After(12 * time.Second):
		t.Fatal("hosted API never opened its listener")
	}
	client := &http.Client{Transport: transport, Timeout: time.Second}
	response, err := client.Get(base.String() + "/healthz")
	if err != nil {
		t.Fatal("hosted API listener did not answer its health check")
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("hosted API health check returned HTTP %d", response.StatusCode)
	}
	proxy := httputil.NewSingleHostReverseProxy(&base)
	proxy.Transport = transport
	proxy.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, _ error) { w.WriteHeader(http.StatusBadGateway) }
	return proxy
}

func TestM20HostedWorkspaceRuntime(t *testing.T) {
	m8Database(t)
	f := newIAM(t)
	c := m20Config(t, f)
	dev := m5Handler(t, f, policy.Native{}, audit.Postgres{}, true)
	h := m20API(t, c)
	raw, err := os.ReadFile("../../contracts/examples/workflow-draft-v1.2.json")
	if err != nil {
		t.Fatal("read workflow fixture")
	}
	const appID = "app.m20_workspace"
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil {
		t.Fatal("decode workflow fixture")
	}
	doc["app_id"] = appID
	raw, err = json.Marshal(doc)
	if err != nil {
		t.Fatal("encode workflow fixture")
	}
	alice := f.token(t, f.aliceSubject, nil)
	bob := f.token(t, f.bobSubject, nil)
	root := "/v1/tenants/" + f.tenantA + "/preview/" + appID
	bobRoot := "/v1/tenants/" + f.tenantB + "/preview/" + appID
	if w := m3Call(dev, "POST", "/v1/tenants/"+f.tenantA+"/metadata/"+appID+"/versions", alice, 0, raw); w.Code != 201 {
		t.Fatalf("development metadata status=%d", w.Code)
	}
	witness := m9rDatasetWitness(t, dev, root+"/versions/1", alice)
	retained := m9rDatasetCreate(t, dev, root+"/datasets", alice, "EMPTY", witness)
	sandbox := m11Create(t, dev, root, alice, witness, "BLOCK", 200)
	bound := root + "/datasets/" + retained.ID + "/bindings/1"
	entity := bound + "/entities/entity.contact"
	sandboxEntity := root + "/datasets/" + sandbox.ID + "/bindings/1/entities/entity.contact"
	old := m5Create(t, dev, entity, alice, "Before cutover")
	if w := m3Call(h, "GET", root+"/datasets/"+retained.ID, alice, 0, nil); w.Code != 200 || !strings.Contains(w.Body.String(), `"environment":"preview"`) {
		t.Fatalf("retained hosted dataset status=%d", w.Code)
	}
	if w := m5Call(h, sandboxEntity+"/query", alice, m5Query()); w.Code != 404 {
		t.Fatalf("sandbox resolved as hosted data: status=%d", w.Code)
	}
	for _, fixture := range []struct{ path, hostedState string }{{entity, "COMMITTED"}, {sandboxEntity, "UNKNOWN"}} {
		key := uuid(t)
		if w := m5Call(dev, fixture.path+"/commands", alice, data.Command{Key: key, Operation: "create", Values: m5Values("Retained receipt")}); w.Code != 200 {
			t.Fatalf("development receipt seed status=%d", w.Code)
		}
		path := root + "/commands/" + key
		if r := m9rReceipt(t, dev, path, alice); r.State != "COMMITTED" || r.RecordID == "" {
			t.Fatal("development did not resolve its receipt")
		}
		if r := m9rReceipt(t, h, path, alice); r.State != fixture.hostedState || (r.RecordID != "") != (fixture.hostedState == "COMMITTED") {
			t.Fatal("hosted receipt lookup lost a workspace receipt or resolved a sandbox receipt")
		}
	}
	record := m5Create(t, h, entity, alice, "After cutover")
	query := m5Query()
	query.Limit = 3
	page := m5Page(t, m5Call(h, entity+"/query", alice, query))
	seen := map[string]any{}
	for _, row := range page.Records {
		seen[row.ID] = row.Values["field.contact.name"]
	}
	if len(seen) != 3 || seen[old.ID] != "Before cutover" || seen[record.ID] != "After cutover" {
		t.Fatal("hosted query missed retained or new record")
	}
	instance := m9Decode(t, m5Call(h, bound+"/workflows/workflow.contact.review/start", alice, map[string]string{
		"record_id": record.ID, "idempotency_key": uuid(t),
	}))
	var batch fwclient.BatchReceipt
	m16bJSON(t, m5Call(h, root+"/batches", alice, fwclient.BatchRequest{
		Key: uuid(t), Scope: fwclient.BatchScope{DatasetID: retained.ID, BindingVersion: 1}, Steps: []fwclient.Step{m19Record("Hosted batch")},
	}), &batch)
	if len(batch.CreatedRecordIDs) != 1 || batch.Caller != f.alice {
		t.Fatal("hosted batch did not commit its record and receipt")
	}
	if w := m5Call(h, entity+"/query", bob, m5Query()); w.Code != 403 {
		t.Fatalf("foreign membership read status=%d", w.Code)
	}
	if w := m3Call(h, "POST", "/v1/tenants/"+f.tenantB+"/metadata/"+appID+"/versions", bob, 0, raw); w.Code != 201 {
		t.Fatalf("tenant B metadata status=%d", w.Code)
	}
	bobWitness := m9rDatasetWitness(t, h, bobRoot+"/versions/1", bob)
	bobDataset := m9rDatasetCreate(t, h, bobRoot+"/datasets", bob, "EMPTY", bobWitness)
	bobRecord := m5Create(t, h, bobRoot+"/datasets/"+bobDataset.ID+"/bindings/1/entities/entity.contact", bob, "Tenant B")
	if w := m5Call(h, strings.Replace(entity, root, bobRoot, 1)+"/query", bob, m5Query()); w.Code != 404 {
		t.Fatalf("foreign dataset resolved under another tenant: status=%d", w.Code)
	}
	m20RecordRLS(t, f, alice, f.tenantA, record.ID, bobRecord.ID)
	m20RecordRLS(t, f, bob, f.tenantB, bobRecord.ID, record.ID)
	m19ReceiptRLS(t, m19Fixture{iam: f}, alice, f.tenantA, batch.ID, 1)
	m19ReceiptRLS(t, m19Fixture{iam: f}, bob, f.tenantB, batch.ID, 0)
	var eventID string
	if err := f.operator.QueryRow(`SELECT e.id::text FROM runtime.event_envelopes e JOIN runtime.outbox_intents i USING(tenant_id,id)
	 WHERE i.tenant_id=$1 AND i.record_id=$2 AND i.event_type='record.created'`, f.tenantA, record.ID).Scan(&eventID); err != nil {
		t.Fatal("hosted create did not commit an event envelope")
	}
	var workflows, batches, evidence int
	if err := f.operator.QueryRow(`SELECT
	  (SELECT count(*) FROM runtime.workflow_outbox WHERE tenant_id=$1 AND instance_id=$2),
	  (SELECT count(*) FROM runtime.command_batch_outbox WHERE tenant_id=$1 AND batch_id=$3),
	  (SELECT count(*) FROM audit.entries WHERE tenant_id=$1 AND allowed AND state ? 'command_batch_id')`, f.tenantA, instance.ID, batch.ID).Scan(&workflows, &batches, &evidence); err != nil || workflows < 1 || batches < 1 || evidence < 1 {
		t.Fatal("hosted workflow or batch missed durable outbox or audit evidence")
	}
	m20TLSDelivery(t, c, f, eventID)
}

func m20RecordRLS(t *testing.T, f *iamFixture, token, tenantID, own, foreign string) {
	t.Helper()
	p, err := f.verifier.Verify(token)
	if err != nil {
		t.Fatal("fixture token verification")
	}
	err = postgres.WithRuntime(context.Background(), f.db, func(ctx context.Context, q postgres.Executor) error {
		if _, err := m3Scope(f, ctx, q, p, tenantID); err != nil {
			return err
		}
		var visible int
		err = q.QueryRowContext(ctx, `SELECT count(*) FROM runtime.records WHERE id IN ($1,$2)`, own, foreign).Scan(&visible)
		if err == nil && visible == 1 {
			err = q.QueryRowContext(ctx, `SELECT count(*) FROM runtime.records WHERE id=$1`, own).Scan(&visible)
			if err == nil && visible == 1 {
				return nil
			}
		}
		t.Error("runtime role did not see exactly its own populated record")
		return err
	})
	if err != nil {
		t.Fatal("runtime record RLS probe failed")
	}
}

func m20TLSDelivery(t *testing.T, c config.Config, f *iamFixture, eventID string) {
	t.Helper()
	sender, senderErr := url.Parse(os.Getenv("EVENT_SENDER_REDIS_URL"))
	receiver, receiverErr := url.Parse(os.Getenv("EVENT_RECEIVER_REDIS_URL"))
	if senderErr != nil || receiverErr != nil {
		t.Fatal("invalid fixture broker URL")
	}
	if sender.Scheme != "rediss" && receiver.Scheme != "rediss" {
		t.Log("TLS broker delivery NOT RUN: fixture supplies no rediss sender/receiver pair")
		return
	}
	host := sender.Hostname()
	if sender.Scheme != "rediss" || receiver.Scheme != "rediss" || sender.Host != receiver.Host || (host != "localhost" && !net.ParseIP(host).IsLoopback()) {
		t.Fatal("hosted event delivery requires an owned local TLS broker with both bindings")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	type deliveryResult struct {
		service string
		err     error
	}
	done := make(chan deliveryResult, 2)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	for service, broker := range map[string]*url.URL{"framework-dispatcher": sender, "framework-worker": receiver} {
		serviceConfig := c
		serviceConfig.EventRedisURL = broker.String()
		go func() { done <- deliveryResult{service, app.Run(ctx, service, serviceConfig, logger)} }()
	}
	remaining := 2
	defer func() {
		cancel()
		for range remaining {
			select {
			case result := <-done:
				if result.err != nil {
					t.Errorf("%s stopped with error: %v", result.service, result.err)
				}
			case <-time.After(12 * time.Second):
				t.Error("hosted delivery process did not shut down")
			}
		}
	}()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		var receipt, evidence bool
		err := f.operator.QueryRowContext(ctx, `SELECT
		 EXISTS(SELECT 1 FROM runtime.event_inbox WHERE tenant_id=$1 AND event_id=$2::uuid),
		 EXISTS(SELECT 1 FROM audit.entries WHERE tenant_id=$1 AND action='events.consume' AND state->>'event_id'=$2::uuid::text)`, f.tenantA, eventID).Scan(&receipt, &evidence)
		if err != nil && ctx.Err() == nil {
			t.Fatal("hosted TLS delivery evidence query failed")
		}
		if err == nil && receipt && evidence {
			return
		}
		select {
		case result := <-done:
			remaining--
			t.Fatalf("%s stopped before hosted TLS receipt: %v", result.service, result.err)
		case <-ctx.Done():
			t.Fatal("hosted TLS delivery did not commit inbox and audit evidence")
		case <-ticker.C:
		}
	}
}

func TestM20HostedStartupReadiness(t *testing.T) {
	m8Database(t)
	f := newIAM(t)
	c := m20Config(t, f)
	c.HTTPAddr = "127.0.0.1:0"
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, tc := range []struct{ name, breakSQL, restoreSQL string }{
		{"migrations", `UPDATE public.goose_db_version SET is_applied=false WHERE version_id=104`, `UPDATE public.goose_db_version SET is_applied=true WHERE version_id=104`},
		{"policy", `ALTER TABLE control.role_versions DISABLE TRIGGER immutable_role_version`, `ALTER TABLE control.role_versions ENABLE TRIGGER immutable_role_version`},
		{"audit", `REVOKE INSERT(request_id) ON audit.entries FROM framework_app`, `GRANT INSERT(request_id) ON audit.entries TO framework_app`},
		{"events", `ALTER TABLE runtime.outbox_intents DISABLE TRIGGER freeze_event`, `ALTER TABLE runtime.outbox_intents ENABLE TRIGGER freeze_event`},
		{"workflows", `ALTER TABLE runtime.workflow_bindings DISABLE TRIGGER immutable_workflow_binding`, `ALTER TABLE runtime.workflow_bindings ENABLE TRIGGER immutable_workflow_binding`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := f.operator.Exec(tc.breakSQL); err != nil {
				t.Fatal("set owned fixture readiness fault")
			}
			t.Cleanup(func() {
				if _, err := f.operator.Exec(tc.restoreSQL); err != nil {
					t.Error("restore owned fixture readiness fault")
				}
			})
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			current := c
			if tc.name == "events" {
				current.EventsEnabled = false // Writes still require the outbox when delivery is paused.
			}
			err := app.Run(ctx, "framework-api", current, logger)
			if err == nil || err.Error() != "hosted workspace "+tc.name+" is unavailable" {
				t.Fatalf("startup did not refuse its %s dependency: %v", tc.name, err)
			}
		})
	}
	if _, err := f.db.Exec(`SELECT * FROM public.goose_db_version`); err == nil {
		t.Fatal("runtime role can read the migration ledger directly")
	}
	m20API(t, c)
}
