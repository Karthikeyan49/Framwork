//go:build integration

package integration

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/audit"
	"github.com/Karthikeyan49/Framwork/internal/compiler"
	"github.com/Karthikeyan49/Framwork/internal/events"
	"github.com/Karthikeyan49/Framwork/internal/metadata"
	"github.com/Karthikeyan49/Framwork/internal/platform/access"
	"github.com/Karthikeyan49/Framwork/internal/platform/httpserver"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/policy"
	"github.com/Karthikeyan49/Framwork/internal/runtime/data"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
	"github.com/jackc/pgx/v5/pgconn"
)

func r020Set(t *testing.T, f *iamFixture, expected int64, terms tenant.EntitlementTerms) tenant.Entitlement {
	t.Helper()
	ctx := context.Background()
	tx, err := f.operator.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		t.Fatal("operator begin", err)
	}
	defer tx.Rollback()
	state, changed, err := (tenant.Store{}).SetEntitlement(ctx, tx, f.tenantA, expected, terms, strings.Repeat("a", 64))
	if err != nil || !changed || tx.Commit() != nil {
		t.Fatal("entitlement fixture write failed", err)
	}
	return state
}

func r020Error(t *testing.T, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	var body httpserver.ErrorResponse
	if w.Code != status || json.Unmarshal(w.Body.Bytes(), &body) != nil || body.Code != code {
		t.Fatalf("got HTTP %d code %q, want %d %q", w.Code, body.Code, status, code)
	}
}

func TestR020RecordCommandsReadAndReplay(t *testing.T) {
	m8Database(t)
	f, h, base, token, app := m5Fixture(t)
	create := data.Command{Key: uuid(t), Operation: "create", Values: m5Values("Committed")}
	var original data.Record
	if w := m5Call(h, base+"/commands", token, create); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &original) != nil {
		t.Fatal("legacy tenant create", w.Code)
	}
	r020Set(t, f, 0, tenant.EntitlementTerms{})
	for _, command := range []data.Command{
		{Operation: "create", Values: m5Values("Denied")},
		{Operation: "update", ID: original.ID, ExpectedVersion: 1, Values: m5Values("Denied")},
		{Operation: "patch", ID: original.ID, ExpectedVersion: 1, Values: map[string]any{"field.contact.name": "Denied"}},
		{Operation: "delete", ID: original.ID, ExpectedVersion: 1},
	} {
		command.Key = uuid(t)
		r020Error(t, m5Call(h, base+"/commands", token, command), 403, tenant.WriteDeniedCode)
	}
	page := m5Page(t, m5Call(h, base+"/query", token, m5Query()))
	if len(page.Records) != 1 || page.Records[0].Version != 1 || page.Records[0].Values["field.contact.name"] != "Committed" {
		t.Fatal("read or no-effect contract violated")
	}
	var replay data.Record
	if w := m5Call(h, base+"/commands", token, create); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &replay) != nil || !replay.Replayed || replay.ID != original.ID || replay.Version != original.Version || len(replay.Values) != 0 {
		t.Fatal("committed command did not replay", w.Code)
	}
	if receipt := m9rReceipt(t, h, m9rReceiptPath(f, app, create.Key), token); receipt.State != "COMMITTED" || receipt.RecordID != original.ID {
		t.Fatal("reconciliation receipt unavailable")
	}
	m9rCommandCounts(t, f, app, 1, 1, 1)
	var denials int
	if err := f.operator.QueryRow(`SELECT count(*) FROM audit.entries WHERE tenant_id=$1 AND action=$2 AND NOT allowed`, f.tenantA, tenant.WriteDeniedCode).Scan(&denials); err != nil || denials != 4 {
		t.Fatal("missing entitlement denial evidence", denials, err)
	}
	var databasePast time.Time
	if err := f.operator.QueryRow(`SELECT clock_timestamp()-interval '5 seconds'`).Scan(&databasePast); err != nil {
		t.Fatal("database clock fixture", err)
	}
	r020Set(t, f, 1, tenant.EntitlementTerms{WritesAllowed: true, WritesUntil: &databasePast})
	r020Error(t, m5Call(h, base+"/commands", token, data.Command{Operation: "create", Values: m5Values("Expired")}), 403, tenant.WriteDeniedCode)
	r020Set(t, f, 2, tenant.EntitlementTerms{WritesAllowed: true})
	m5Create(t, h, base, token, "Restored")
}

func TestR020BulkCopyKeepsCheckpointWhileDisabled(t *testing.T) {
	m8Database(t)
	f, h, base, token, app := m5Fixture(t)
	m5Create(t, h, base, token, "First populated row")
	m5Create(t, h, base, token, "Second populated row")
	root := "/v1/tenants/" + f.tenantA + "/preview/" + app
	witness := m9rDatasetWitness(t, h, root+"/versions/1", token)
	ds := m9rDatasetCreate(t, h, root+"/datasets", token, "ADOPT", witness)
	path := root + "/datasets/" + ds.ID
	r020Set(t, f, 0, tenant.EntitlementTerms{})
	r020Error(t, m5Call(h, path+"/verify", token, struct{}{}), 403, tenant.WriteDeniedCode)
	var adoption data.Dataset
	if w := m3Call(h, "GET", path, token, 0, nil); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &adoption) != nil || adoption.State != "ADOPTING" || adoption.VerifiedRows != 0 {
		t.Fatal("disabled adoption changed durable progress")
	}
	r020Set(t, f, 1, tenant.EntitlementTerms{WritesAllowed: true})
	if w := m5Call(h, path+"/verify", token, struct{}{}); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &adoption) != nil || adoption.State != "OPEN" || adoption.VerifiedRows != 2 {
		t.Fatal("enabled adoption did not resume")
	}
	raw, err := os.ReadFile("../../contracts/examples/contacts-draft-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	target := shadowSource(t, h, token, f.tenantA, app, 2, raw, func(d *metadata.Document) { addCount(d, "integer", false) })
	r020Set(t, f, 2, tenant.EntitlementTerms{})
	if w := m5Call(h, path+"/verify", token, struct{}{}); w.Code != 200 {
		t.Fatal("already-open adoption did not reconcile")
	}
	x := shadowPrepare(t, h, token, path, 1, target, compiler.EvolutionIntent{})
	evolutionPath := path + "/evolutions/" + x.ID
	r020Error(t, m5Call(h, evolutionPath+"/advance", token, map[string]int64{"expected_checkpoint": x.Checkpoint}), 403, tenant.WriteDeniedCode)
	var same data.Evolution
	w := m3Call(h, "GET", evolutionPath, token, 0, nil)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &same) != nil || same.Checkpoint != x.Checkpoint || same.CopiedRows != 0 {
		t.Fatal("disabled copy changed the checkpoint")
	}
	r020Set(t, f, 3, tenant.EntitlementTerms{WritesAllowed: true})
	if resumed := shadowStep(t, h, token, path, same, "advance"); resumed.CopiedRows != 2 || resumed.Checkpoint <= same.Checkpoint {
		t.Fatal("enabled bulk copy did not resume")
	}
}

func TestR020WorkflowJobNoEffect(t *testing.T) {
	m := m9Setup(t, nil)
	x := m.start(t, "entitlement-existing")
	// Move through the start state so the next step has a real activity effect.
	m.step(t)
	x = m.get(t, x.ID)
	m.counts(t, x, 0)
	lease, found, err := m.worker.Claim(context.Background())
	if err != nil || !found {
		t.Fatal("activity lease unavailable", err)
	}
	r020Set(t, m.f, 0, tenant.EntitlementTerms{})
	if err = m.worker.Step(context.Background(), lease); !errors.Is(err, tenant.ErrWriteEntitlement) {
		t.Fatal("leased workflow did not deny new effects", err)
	}
	if current := m.get(t, x.ID); current.Version != x.Version {
		t.Fatal("disabled step advanced the workflow")
	}
	m.counts(t, x, 0)
	if same := m.start(t, "entitlement-existing"); same.ID != x.ID || same.Version != x.Version {
		t.Fatal("existing workflow start did not replay")
	}
	r020Error(t, m5Call(m.handler, m.base+"/start", m.token, map[string]string{"record_id": m.record.ID, "idempotency_key": "entitlement-denied"}), 403, tenant.WriteDeniedCode)
	var workerDenials int
	if err = m.f.operator.QueryRow(`SELECT count(*) FROM audit.entries WHERE tenant_id=$1 AND action=$2 AND NOT allowed AND state->>'workflow_instance_id'=$3`, m.f.tenantA, tenant.WriteDeniedCode, x.ID).Scan(&workerDenials); err != nil || workerDenials != 1 {
		t.Fatal("missing worker denial evidence", err)
	}
	r020Set(t, m.f, 1, tenant.EntitlementTerms{WritesAllowed: true})
	// A compatible lease resumes through the normal workflow dispatcher.
	resumed := m.until(t, x.ID, "WAITING_APPROVAL")
	m.counts(t, resumed, 1)
}

func TestR020EventJobNoEffectAndCompletedReplay(t *testing.T) {
	m8Database(t)
	f, h, base, token, _ := m5Fixture(t)
	m5Create(t, h, base, token, "Completed event")
	db, worker := m8Roles(t)
	d := events.Dispatcher{DB: db}
	c := m8Consumer(worker)
	ctx := context.Background()
	first := m8Claim(t, d)
	if err := d.Finish(ctx, first, true); err != nil || c.Consume(ctx, first) != nil {
		t.Fatal("enabled delivery failed", err)
	}
	m5Create(t, h, base, token, "Pending event")
	second := m8Claim(t, d)
	if err := d.Finish(ctx, second, true); err != nil {
		t.Fatal("pending delivery setup", err)
	}
	r020Set(t, f, 0, tenant.EntitlementTerms{})
	if err := c.Consume(ctx, second); !errors.Is(err, tenant.ErrWriteEntitlement) {
		t.Fatal("event consumer did not deny new effects", err)
	}
	if err := c.Consume(ctx, first); err != nil {
		t.Fatal("committed delivery replay failed", err)
	}
	m8AssertCounts(t, f.operator, f.tenantA, 1)
	var denials int
	if err := f.operator.QueryRow(`SELECT count(*) FROM audit.entries WHERE tenant_id=$1 AND action=$2 AND NOT allowed AND state->>'event_id'=$3`, f.tenantA, tenant.WriteDeniedCode, second.EventID).Scan(&denials); err != nil || denials != 1 {
		t.Fatal("missing event denial evidence", err)
	}
	r020Set(t, f, 1, tenant.EntitlementTerms{WritesAllowed: true})
	if err := c.Consume(ctx, second); err != nil {
		t.Fatal("enabled delivery did not resume", err)
	}
	m8AssertCounts(t, f.operator, f.tenantA, 2)
}

func r020Operator(db *sql.DB) http.Handler {
	api := access.OperatorAPI{DB: db}
	return httpserver.Handler(httpserver.Options{Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)), Register: api.Register, AllowPUT: api.AcceptsPUT})
}

func r020OperatorCall(h http.Handler, method, path, body string, verified bool) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if verified {
		// Populate the post-handshake transport state. The listener's TLS setup
		// supplies these chains in production and does not trust HTTP headers.
		r.TLS = &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{{Raw: []byte("test operator certificate")}}}}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestR020OperatorCASAndForcedRLS(t *testing.T) {
	m8Database(t)
	f := newIAM(t)
	h := r020Operator(f.operator)
	path := "/v1/operator/tenants/" + f.tenantA + "/entitlements"
	const create = `{"expected_revision":0,"writes_allowed":false,"seat_limit":3}`
	r020Error(t, r020OperatorCall(h, "PUT", path, create, false), 403, "forbidden")
	r020Error(t, r020OperatorCall(h, "GET", path, "", true), 404, "not_found")
	r020Error(t, r020OperatorCall(h, "PUT", path, `{"expected_revision":0}`, true), 400, "invalid_entitlement")
	r020Error(t, r020OperatorCall(h, "PUT", path, `{"expected_revision":0,"writes_allowed":true,"writes_allowed":false}`, true), 400, "invalid_entitlement")
	r020Error(t, r020OperatorCall(r020Operator(f.db), "PUT", path, create, true), 503, "service_unavailable")
	if w := r020OperatorCall(f.handler(audit.Postgres{}, policy.Native{}), "GET", path, "", true); w.Code != 404 {
		t.Fatal("operator route exposed on runtime listener", w.Code)
	}
	var first, replay, changed tenant.Entitlement
	if w := r020OperatorCall(h, "PUT", path, create, true); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &first) != nil || first.Revision != 1 || first.WritesAllowed || first.SeatLimit == nil || *first.SeatLimit != 3 || len(first.ChangedBy) != 64 || first.ChangedAt.IsZero() {
		t.Fatal("operator did not persist bounded attributed terms", w.Code)
	}
	if w := r020OperatorCall(h, "PUT", path, create, true); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &replay) != nil || replay.Revision != first.Revision || !replay.ChangedAt.Equal(first.ChangedAt) {
		t.Fatal("identical retry changed the entitlement", w.Code)
	}
	r020Error(t, r020OperatorCall(h, "PUT", path, `{"expected_revision":0,"writes_allowed":true}`, true), 409, "entitlement_revision_conflict")
	if w := r020OperatorCall(h, "PUT", path, `{"expected_revision":1,"writes_allowed":true}`, true); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &changed) != nil || changed.Revision != 2 || !changed.WritesAllowed || changed.SeatLimit != nil {
		t.Fatal("valid revision did not replace terms", w.Code)
	}
	if w := r020OperatorCall(h, "PUT", strings.Replace(path, f.tenantA, f.tenantB, 1), `{"expected_revision":0,"writes_allowed":true}`, true); w.Code != 200 {
		t.Fatal("cross-tenant operator fixture", w.Code)
	}
	var auditUpdates int
	if err := f.operator.QueryRow(`SELECT count(*) FROM audit.entries WHERE tenant_id=$1 AND action='operator.entitlement.put' AND allowed AND writer_role='framework_migrator' AND state->>'operator_ref'=$2`, f.tenantA, first.ChangedBy).Scan(&auditUpdates); err != nil || auditUpdates != 2 {
		t.Fatal("operator change evidence missing or duplicated", auditUpdates, err)
	}
	var forced bool
	if err := f.operator.QueryRow(`SELECT relrowsecurity AND relforcerowsecurity FROM pg_class WHERE oid='control.tenant_entitlements'::regclass`).Scan(&forced); err != nil || !forced {
		t.Fatal("entitlement table lacks forced RLS", err)
	}
	_, worker := m8Roles(t)
	for _, db := range []*sql.DB{f.db, worker} {
		r7bDenied(t, db, `SELECT * FROM control.tenant_entitlements WHERE tenant_id=$1`, f.tenantA)
		r7bDenied(t, db, `UPDATE control.tenant_entitlements SET writes_allowed=false WHERE tenant_id=$1`, f.tenantA)
	}
	r7bDenied(t, worker, `SELECT * FROM control.lock_tenant_write_entitlement($1)`, f.tenantA)
	p, err := f.verifier.Verify(f.token(t, f.aliceSubject, nil))
	if err != nil {
		t.Fatal(err)
	}
	err = postgres.WithRuntime(context.Background(), f.db, func(ctx context.Context, q postgres.Executor) error {
		if _, err := m3Scope(f, ctx, q, p, f.tenantA); err != nil {
			return err
		}
		_, err := q.ExecContext(ctx, `SELECT * FROM control.lock_tenant_write_entitlement($1)`, f.tenantB)
		return err
	})
	var pg *pgconn.PgError
	if !errors.As(err, &pg) || pg.Code != "42501" {
		t.Fatal("scoped API credential probed a different tenant", err)
	}
	tx, err := f.operator.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`SET LOCAL ROLE framework_schema_owner`); err != nil {
		t.Fatal("forced RLS probe cannot assume table owner", err)
	}
	result, err := tx.Exec(`UPDATE control.tenant_entitlements SET writes_allowed=false WHERE tenant_id=$1`, f.tenantA)
	if err != nil {
		t.Fatal("forced RLS owner update probe", err)
	}
	if rows, err := result.RowsAffected(); err != nil || rows != 0 {
		t.Fatal("forced RLS allowed owner DML without the operator policy", rows, err)
	}
}

func TestR020InitialEntitlementFencesAnOlderSnapshot(t *testing.T) {
	m8Database(t)
	f := newIAM(t)
	p, err := f.verifier.Verify(f.token(t, f.aliceSubject, nil))
	if err != nil {
		t.Fatal(err)
	}
	store := tenant.Store{}
	ctx := context.Background()
	err = postgres.WithRuntime(ctx, f.db, func(ctx context.Context, q postgres.Executor) error {
		a, err := m3Scope(f, ctx, q, p, f.tenantA)
		if err != nil {
			return err
		}
		r020Set(t, f, 0, tenant.EntitlementTerms{})
		return store.RequireWrites(ctx, q, a)
	})
	var pg *pgconn.PgError
	if !errors.As(err, &pg) || pg.Code != "40001" {
		t.Fatal("old snapshot did not abort on the first entitlement PUT", err)
	}
	err = postgres.WithRuntime(ctx, f.db, func(ctx context.Context, q postgres.Executor) error {
		a, err := m3Scope(f, ctx, q, p, f.tenantA)
		if err != nil {
			return err
		}
		return store.RequireWrites(ctx, q, a)
	})
	if !errors.Is(err, tenant.ErrWriteEntitlement) {
		t.Fatal("fresh snapshot did not observe entitlement", err)
	}
	if _, err = f.operator.Exec(`DROP FUNCTION control.lock_tenant_write_entitlement(uuid)`); err != nil {
		t.Fatal("partial catalog fixture", err)
	}
	err = postgres.WithRuntime(ctx, f.db, func(ctx context.Context, q postgres.Executor) error {
		a, err := m3Scope(f, ctx, q, p, f.tenantA)
		if err != nil {
			return err
		}
		return store.RequireWrites(ctx, q, a)
	})
	if !errors.As(err, &pg) || pg.Code != "42883" {
		t.Fatal("partially present entitlement migration must fail closed", err)
	}
}

func TestR020ConcurrentSeatAllocationAndExactCount(t *testing.T) {
	m8Database(t)
	f := newIAM(t)
	ctx := context.Background()
	allocate := func(user string, active bool) error {
		tx, err := f.operator.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err = (tenant.Store{}).Provision(ctx, tx, f.tenantA, "Test workspace", user, "member", active); err != nil {
			return err
		}
		return tx.Commit()
	}
	var returning string
	if err := f.operator.QueryRow(`INSERT INTO iam.users(issuer,subject,name) VALUES('r020-test',$1,'Returning member') RETURNING id`, uuid(t)).Scan(&returning); err != nil {
		t.Fatal("returning member fixture", err)
	}
	if err := allocate(returning, false); err != nil {
		t.Fatal("inactive membership fixture", err)
	}
	limit := 3
	r020Set(t, f, 0, tenant.EntitlementTerms{SeatLimit: &limit})
	start := make(chan struct{})
	type result struct {
		user string
		err  error
	}
	results := make(chan result, 2)
	for _, user := range []string{f.bob, returning} {
		go func() {
			<-start
			results <- result{user, allocate(user, true)}
		}()
	}
	close(start)
	var winner, loser string
	for range 2 {
		r := <-results
		switch {
		case r.err == nil && winner == "":
			winner = r.user
		case errors.Is(r.err, tenant.ErrSeatLimit) && loser == "":
			loser = r.user
		default:
			t.Fatal("expected exactly one winner and one seat rejection", r.err)
		}
	}
	if err := allocate(winner, true); err != nil {
		t.Fatal("active member consumed another seat", err)
	}
	if err := allocate(winner, false); err != nil {
		t.Fatal("seat restriction blocked removal", err)
	}
	if err := allocate(loser, true); err != nil {
		t.Fatal("seat was not freed by removal", err)
	}
	if _, err := f.operator.Exec(`WITH added AS (
		INSERT INTO iam.users(issuer,subject,name) SELECT 'r020-test',gen_random_uuid()::text,'Count fixture' FROM generate_series(1,115) RETURNING id
	) INSERT INTO iam.memberships(tenant_id,user_id,role,active)
	SELECT $1,id,'member',row_number() OVER (ORDER BY id)<=105 FROM added`, f.tenantB); err != nil {
		t.Fatal("populate unpaged count fixture", err)
	}
	h := f.handler(audit.Postgres{}, policy.Native{})
	check := func(w *httptest.ResponseRecorder, id string, want int64) {
		t.Helper()
		var count tenant.MemberCount
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &count) != nil || count.TenantID != id || count.ActiveMembers != want {
			t.Fatalf("count: HTTP %d, active %d, want %d", w.Code, count.ActiveMembers, want)
		}
	}
	api := r020Operator(f.operator)
	check(r020OperatorCall(api, "GET", "/v1/operator/tenants/"+f.tenantA+"/member-count", "", true), f.tenantA, 3)
	check(r020OperatorCall(api, "GET", "/v1/operator/tenants/"+f.tenantB+"/member-count", "", true), f.tenantB, 106)
	check(call(h, "/v1/tenants/"+f.tenantB+"/member-count", f.token(t, f.bobSubject, nil), nil, ""), f.tenantB, 106)
	r020Error(t, call(h, "/v1/tenants/"+f.tenantA+"/member-count", f.token(t, f.viewerSubject, nil), nil, ""), 403, "forbidden")
}
