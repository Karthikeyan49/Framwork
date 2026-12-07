//go:build integration

package integration

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Karthikeyan49/Framwork/db/migrations"
	"github.com/Karthikeyan49/Framwork/internal/config"
	"github.com/Karthikeyan49/Framwork/internal/events"
	"github.com/Karthikeyan49/Framwork/internal/identity"
	"github.com/Karthikeyan49/Framwork/internal/platform/app"
	"github.com/Karthikeyan49/Framwork/internal/platform/jobs"
	"github.com/Karthikeyan49/Framwork/internal/runtime/workflow"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/pressly/goose/v3"
)

const m21Principal = "framework_worker"

func m21Operator(t *testing.T, db *sql.DB, query string, args ...any) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal("operator transaction unavailable")
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `SELECT set_config('app.operator_ref','M21-fixture',true)`); err != nil {
		t.Fatal("operator transaction setup")
	}
	if _, err = tx.ExecContext(ctx, query, args...); err != nil {
		return err
	}
	return tx.Commit()
}

func m21Configure(t *testing.T, db *sql.DB, burst int) {
	t.Helper()
	if err := m21Operator(t, db, `SELECT control.configure_worker_pools($1)`, burst); err != nil {
		t.Fatalf("configure worker pools: %s", m21SQLState(err))
	}
}

func m21Membership(t *testing.T, db *sql.DB, tenant string, enabled bool) error {
	t.Helper()
	return m21Operator(t, db, `SELECT control.assign_worker_pool_member($1,$2::uuid,$3)`, m21Principal, tenant, enabled)
}

func m21Assign(t *testing.T, db *sql.DB, tenant string, enabled bool) {
	t.Helper()
	if err := m21Membership(t, db, tenant, enabled); err != nil {
		t.Fatalf("change worker pool membership: %s", m21SQLState(err))
	}
}

func m21SQLState(err error) string {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		return pg.Code
	}
	return "no SQLSTATE"
}

func TestM21AssignmentValidationAndIdempotency(t *testing.T) {
	m8Database(t)
	f := newIAM(t)
	_, worker := m8Roles(t)
	for _, tc := range []struct {
		operation string
		query     string
	}{
		{"assign", `SELECT control.assign_worker_pool_member('framework_worker',NULL,true)`},
		{"configure", `SELECT control.configure_worker_pools(1)`},
		{"settings", `SELECT * FROM control.worker_pool_settings`},
		{"cursor", `SELECT * FROM control.worker_pool_cursor`},
	} {
		if _, err := worker.Exec(tc.query); m21SQLState(err) != "42501" {
			t.Fatal("worker privilege was granted for", tc.operation)
		}
	}
	for _, signature := range []string{
		"control.bind_worker_job(uuid,uuid,text,bigint,uuid,text)", "control.worker_authority()",
		"control.assigned_workflow()", "control.claim_workflow(uuid)", "control.claim_event(uuid)",
		"control.resolve_event_v2(uuid,uuid,text,text,bigint,uuid)", "control.assign_worker_pool_member(text,uuid,boolean)",
	} {
		var safe bool
		err := f.operator.QueryRow(`SELECT prosecdef AND proowner='framework_schema_owner'::regrole
		 AND EXISTS(SELECT 1 FROM unnest(proconfig) option WHERE replace(option,' ','')='search_path=pg_catalog,pg_temp')
		 FROM pg_catalog.pg_proc WHERE oid=to_regprocedure($1)`, signature).Scan(&safe)
		if err != nil || !safe {
			t.Fatal("fixed catalog lookup or definer ownership was lost for", signature)
		}
	}
	if err := m21Membership(t, f.operator, f.tenantB, true); m21SQLState(err) != "P0001" {
		t.Fatal("pool membership requires the hosted database opt-in")
	}
	var active int
	if err := f.operator.QueryRow(`SELECT count(*) FROM control.worker_principals WHERE role_name=$1 AND active`, m21Principal).Scan(&active); err != nil || active != 1 {
		t.Fatal("default principal must have the original single tenant")
	}
	for _, tenant := range []string{f.tenantB, f.tenantA} {
		if _, err := f.operator.Exec(`SELECT control.assign_worker($1,$2::uuid,true)`, m21Principal, tenant); err != nil {
			t.Fatal("single-tenant re-pointing must remain available")
		}
		var assigned string
		if err := f.operator.QueryRow(`SELECT tenant_id::text FROM control.worker_principals WHERE role_name=$1 AND active`, m21Principal).
			Scan(&assigned); err != nil || assigned != tenant {
			t.Fatal("legacy re-pointing did not select its requested workspace")
		}
		if err := f.operator.QueryRow(`SELECT count(*) FROM control.worker_principals WHERE role_name=$1`, m21Principal).Scan(&active); err != nil || active != 1 {
			t.Fatal("legacy re-pointing retained a second tenant")
		}
	}
	m21Configure(t, f.operator, 1)
	m21Configure(t, f.operator, 1)
	for _, service := range []string{"framework-api", "framework-worker", "framework-dispatcher"} {
		c, err := config.Load(os.Getenv)
		if err != nil {
			t.Fatal("preview configuration unavailable")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		err = app.Run(ctx, service, c, slog.New(slog.NewTextHandler(io.Discard, nil)))
		cancel()
		if err == nil || err.Error() != "worker pools require the hosted workspace profile" {
			t.Fatal("preview process did not refuse a pooled database", service)
		}
	}
	if err := m21Operator(t, f.operator, `SELECT control.assign_worker_pool_member('framework_app',$1,true)`, f.tenantB); m21SQLState(err) != "P0001" {
		t.Fatal("unsafe principal was accepted")
	}
	if err := m21Membership(t, f.operator, uuid(t), true); m21SQLState(err) != "P0001" {
		t.Fatal("unknown tenant was accepted")
	}
	if _, err := f.operator.Exec(`SELECT control.assign_worker_pool_member($1,$2::uuid,true)`, m21Principal, f.tenantB); m21SQLState(err) != "P0001" {
		t.Fatal("operator reference was optional")
	}
	m21Assign(t, f.operator, f.tenantB, true)
	var epoch, repeated int64
	epochQuery := `SELECT assignment_epoch FROM control.worker_principals WHERE role_name=$1 AND tenant_id=$2`
	if err := f.operator.QueryRow(epochQuery, m21Principal, f.tenantB).Scan(&epoch); err != nil {
		t.Fatal("missing enrolled pair")
	}
	m21Assign(t, f.operator, f.tenantB, true)
	if err := f.operator.QueryRow(epochQuery, m21Principal, f.tenantB).Scan(&repeated); err != nil || epoch != repeated {
		t.Fatal("idempotent enrollment changed the fence")
	}
	if err := m21Operator(t, f.operator, `SELECT control.configure_worker_pools(0)`); m21SQLState(err) != "P0001" {
		t.Fatal("cannot disable profile while pool membership is active")
	}
	if _, err := f.operator.Exec(`UPDATE iam.tenants SET active=false WHERE id=$1`, f.tenantB); err != nil {
		t.Fatal("close workspace fixture")
	}
	m21Assign(t, f.operator, f.tenantB, false)
	m21Assign(t, f.operator, f.tenantB, false)
	if err := m21Membership(t, f.operator, f.tenantB, true); m21SQLState(err) != "P0001" {
		t.Fatal("closed tenant was re-enrolled")
	}
	var adds, removals, configs int
	if err := f.operator.QueryRow(`SELECT
	   count(*) FILTER(WHERE action='operator.worker_pool_membership' AND tenant_id=$1 AND resource=$2 AND state->>'enabled'='true'),
	   count(*) FILTER(WHERE action='operator.worker_pool_membership' AND tenant_id=$1 AND resource=$2 AND state->>'enabled'='false'),
	   count(*) FILTER(WHERE action='operator.worker_pool_config')
	  FROM audit.entries WHERE writer_role='framework_migrator' AND request_id='M21-fixture'
	  AND state->>'operator_ref'=request_id`, f.tenantB, m21Principal).Scan(&adds, &removals, &configs); err != nil || adds != 1 || removals != 1 || configs != 1 {
		t.Fatalf("expected one audit per changed state, got %d/%d/%d", adds, removals, configs)
	}
	m21Configure(t, f.operator, 0)
}

func m21StartB(t *testing.T, m *m9Fixture) workflow.Instance {
	t.Helper()
	bob := m.f.token(t, m.f.bobSubject, nil)
	if r := m3Call(m.handler, "POST", "/v1/tenants/"+m.f.tenantB+"/metadata/"+m.app+"/versions", bob, 0, m.raw); r.Code != 201 {
		t.Fatal("tenant B metadata", r.Code)
	}
	entity := strings.Replace(m.entity, m.f.tenantA, m.f.tenantB, 1)
	record := m5Create(t, m.handler, entity, bob, "Tenant B source")
	base := strings.Replace(m.base, m.f.tenantA, m.f.tenantB, 1)
	return m9Decode(t, m5Call(m.handler, base+"/start", bob, map[string]string{"record_id": record.ID, "idempotency_key": "tenant-b"}))
}

func m21WorkflowClaim(t *testing.T, m *m9Fixture, pickup bool) jobs.WorkflowLease {
	t.Helper()
	var l jobs.WorkflowLease
	var found bool
	var err error
	if pickup {
		l, found, err = jobs.AssignedWorkflow(context.Background(), m.db)
	} else {
		l, found, err = jobs.ClaimWorkflow(context.Background(), m.worker.dispatcher, uuid(t))
	}
	if err != nil || !found {
		t.Fatalf("expected workflow offer, pickup=%t: %s", pickup, m21SQLState(err))
	}
	return l
}

func m21RequireWorkflowBind(t *testing.T, tx *sql.Tx, l jobs.WorkflowLease, want bool) {
	t.Helper()
	if ok, err := bindM9R(tx, l); err != nil || ok != want {
		t.Fatalf("workflow binding=%t want=%t: %s", ok, want, m21SQLState(err))
	}
}

func m21ResolveActor(t *testing.T, tx *sql.Tx, job, expected string) {
	t.Helper()
	u, err := (identity.Store{}).ResolveWorker(context.Background(), tx, job)
	if err != nil || u.ID() != expected {
		t.Fatal("worker did not resolve the job's delegated actor")
	}
}

func m21Begin(t *testing.T, conn *sql.Conn, level sql.IsolationLevel) *sql.Tx {
	t.Helper()
	tx, err := conn.BeginTx(context.Background(), &sql.TxOptions{Isolation: level})
	if err != nil {
		t.Fatal("worker transaction unavailable")
	}
	t.Cleanup(func() { _ = tx.Rollback() })
	return tx
}

func m21RequireWorkflowVisibility(t *testing.T, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, l jobs.WorkflowLease, want int) {
	t.Helper()
	var count int
	if err := q.QueryRowContext(context.Background(), `SELECT count(*) FROM runtime.workflow_instances WHERE tenant_id=$1 AND id=$2`,
		l.Ticket.TenantID(), l.Ticket.JobID()).Scan(&count); err != nil || count != want {
		t.Fatalf("visible workflows=%d want=%d: %s", count, want, m21SQLState(err))
	}
}

// TestM21AssignWorkerKeepsMovedGuards: 00108 moved the operator and principal checks of control.assign_worker
// into control.worker_assignment_role. The latest assign_worker must still refuse non-operators and every unsafe
// principal with the original messages, and must run the shared check before it touches an assignment.
func TestM21AssignWorkerKeepsMovedGuards(t *testing.T) {
	m8Database(t)
	f := newIAM(t)
	_, worker := m8Roles(t)
	if _, err := worker.Exec(`SELECT control.assign_worker('framework_worker',$1::uuid,true)`, f.tenantB); m21SQLState(err) != "42501" {
		t.Fatal("a worker may call assign_worker")
	}
	before := 0
	if err := f.operator.QueryRow(`SELECT count(*) FROM control.worker_principals`).Scan(&before); err != nil {
		t.Fatal("worker assignments unreadable")
	}
	for _, principal := range []string{"framework_app", "framework_migrator", "framework_dispatcher", "operator", "missing_role", "Bad-Name"} {
		_, err := f.operator.Exec(`SELECT control.assign_worker($1,$2::uuid,true)`, principal, f.tenantB)
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.Code != "P0001" || pg.Message != "unsafe worker principal" {
			t.Fatalf("assign_worker accepted unsafe principal %q: %s", principal, m21SQLState(err))
		}
	}
	after := 0
	if err := f.operator.QueryRow(`SELECT count(*) FROM control.worker_principals`).Scan(&after); err != nil || after != before {
		t.Fatal("a refused assignment changed worker assignments")
	}
	var guarded, callsFirst bool
	if err := f.operator.QueryRow(`SELECT
	  position('session_user<>''framework_migrator''' in replace(h.prosrc,' ',''))>0
	  AND position('operator required' in h.prosrc)>0 AND position('unsafe worker principal' in h.prosrc)>0,
	  position('control.worker_assignment_role(principal_name)' in a.prosrc)>0
	  AND position('control.worker_assignment_role(principal_name)' in a.prosrc)<position('INSERT' in a.prosrc)
	  AND position('control.worker_assignment_role(principal_name)' in a.prosrc)<position('DELETE' in a.prosrc)
	 FROM pg_catalog.pg_proc h, pg_catalog.pg_proc a
	 WHERE h.oid=to_regprocedure('control.worker_assignment_role(text)')
	  AND a.oid=to_regprocedure('control.assign_worker(text,uuid,boolean)')`).Scan(&guarded, &callsFirst); err != nil {
		t.Fatal("assignment functions missing")
	}
	if !guarded || !callsFirst {
		t.Fatalf("moved guards lost: helper guarded=%v, assign_worker checks before writing=%v", guarded, callsFirst)
	}
}

func TestM21PoolWorkflowAndEventConfinement(t *testing.T) {
	m := m9Setup(t, nil)
	a, b := m.start(t, "tenant-a"), m21StartB(t, m)
	worker := m9RSecondPrincipal(t, m)
	var principal string
	if err := worker.QueryRow(`SELECT session_user`).Scan(&principal); err != nil || principal == m21Principal {
		t.Fatal("independent pool login unavailable")
	}
	m21Configure(t, m.f.operator, 1)
	m21Assign(t, m.f.operator, m.f.tenantA, false)
	for _, tenant := range []string{m.f.tenantA, m.f.tenantB} {
		if err := m21Operator(t, m.f.operator, `SELECT control.assign_worker_pool_member($1,$2::uuid,true)`, principal, tenant); err != nil {
			t.Fatalf("enroll tenant in named pool: %s", m21SQLState(err))
		}
	}
	m.db, m.worker.DB = worker, worker
	for range 2 {
		m21WorkflowClaim(t, m, false)
	}
	workflowA, workflowB := m21WorkflowClaim(t, m, true), m21WorkflowClaim(t, m, true)
	if workflowA.Ticket.TenantID() != m.f.tenantA {
		workflowA, workflowB = workflowB, workflowA
	}
	if workflowA.Ticket.JobID() != a.ID || workflowB.Ticket.JobID() != b.ID {
		t.Fatal("one worker must pick up both tenant offers")
	}
	ctx := context.Background()
	conn, err := m.db.Conn(ctx)
	if err != nil {
		t.Fatal("dedicated worker connection")
	}
	t.Cleanup(func() { _ = conn.Close() })
	tx := m21Begin(t, conn, sql.LevelRepeatableRead)
	m21RequireWorkflowBind(t, tx, workflowA, true)
	m21ResolveActor(t, tx, workflowA.Ticket.JobID(), m.f.alice)
	m21RequireWorkflowVisibility(t, tx, workflowA, 1)
	m21RequireWorkflowVisibility(t, tx, workflowB, 0)
	for _, tc := range []struct {
		lease jobs.WorkflowLease
		n     int64
	}{{workflowA, 1}, {workflowB, 0}} {
		result, err := tx.Exec(`UPDATE runtime.workflow_instances SET due_at=due_at WHERE tenant_id=$1 AND id=$2`,
			tc.lease.Ticket.TenantID(), tc.lease.Ticket.JobID())
		if err != nil {
			t.Fatalf("scoped update failed: %s", m21SQLState(err))
		}
		if n, err := result.RowsAffected(); err != nil || n != tc.n {
			t.Fatalf("scoped update affected %d rows, want %d", n, tc.n)
		}
	}
	m21RequireWorkflowBind(t, tx, workflowB, false)
	m21RequireWorkflowBind(t, tx, workflowB, false)
	m21RequireWorkflowVisibility(t, tx, workflowA, 0)
	m21RequireWorkflowVisibility(t, tx, workflowB, 0)
	if err = tx.Rollback(); err != nil {
		t.Fatal("rollback confinement probe")
	}
	tx = m21Begin(t, conn, sql.LevelRepeatableRead)
	m21RequireWorkflowBind(t, tx, workflowA, true)
	m21ResolveActor(t, tx, workflowA.Ticket.JobID(), m.f.alice)
	if _, err = tx.Exec(`SELECT set_config('app.tenant_id',current_setting('app.tenant_id'),false),
		set_config('app.job_id',current_setting('app.job_id'),false),
		set_config('app.actor_id',current_setting('app.actor_id'),false),
		set_config('app.auth_issuer',current_setting('app.auth_issuer'),false),
		set_config('app.auth_subject',current_setting('app.auth_subject'),false)`); err != nil {
		t.Fatal("retain the delegated settings on the test connection")
	}
	if err = tx.Commit(); err != nil {
		t.Fatal("commit the authorized test transaction")
	}
	m21RequireWorkflowVisibility(t, conn, workflowA, 0)
	m21RequireWorkflowVisibility(t, conn, workflowB, 0)
	tx = m21Begin(t, conn, sql.LevelRepeatableRead)
	if _, err = tx.Exec(`SAVEPOINT before_binding`); err != nil {
		t.Fatal("savepoint setup")
	}
	m21RequireWorkflowBind(t, tx, workflowA, false)
	if _, err = tx.Exec(`ROLLBACK TO SAVEPOINT before_binding`); err != nil {
		t.Fatal("savepoint rollback")
	}
	if _, err = tx.Exec(`RELEASE SAVEPOINT before_binding`); err != nil {
		t.Fatal("savepoint release")
	}
	m21RequireWorkflowBind(t, tx, workflowB, true)
	m21ResolveActor(t, tx, workflowB.Ticket.JobID(), m.f.bob)
	m21RequireWorkflowVisibility(t, tx, workflowB, 1)
	if _, err = tx.Exec(`UPDATE runtime.workflow_instances SET state_id='state.unavailable' WHERE tenant_id=$1 AND id=$2`,
		workflowB.Ticket.TenantID(), workflowB.Ticket.JobID()); m21SQLState(err) != "42501" {
		t.Fatal("named worker did not enforce the pinned transition guard")
	}
	if err = tx.Rollback(); err != nil {
		t.Fatal("rollback second confinement probe")
	}
	for _, l := range []jobs.WorkflowLease{workflowA, workflowB} {
		if err = m.worker.Step(ctx, l); err != nil {
			t.Fatalf("pooled workflow execution: %s", m21SQLState(err))
		}
		var version int
		if err = m.f.operator.QueryRow(`SELECT version FROM runtime.workflow_instances WHERE tenant_id=$1 AND id=$2`,
			l.Ticket.TenantID(), l.Ticket.JobID()).Scan(&version); err != nil || version <= 1 {
			t.Fatal("workflow did not advance")
		}
	}
	tx = m21Begin(t, conn, sql.LevelRepeatableRead)
	m21RequireWorkflowBind(t, tx, workflowA, false)
	_ = tx.Rollback()

	m21DeliverBoth(t, m, conn, principal)
}

func m21DeliverBoth(t *testing.T, m *m9Fixture, conn *sql.Conn, principal string) {
	t.Helper()
	ctx := context.Background()
	d := events.Dispatcher{DB: m.worker.dispatcher}
	eventA, eventB := m8Claim(t, d), m8Claim(t, d)
	if eventA.TenantID != m.f.tenantA {
		eventA, eventB = eventB, eventA
	}
	if eventA.TenantID != m.f.tenantA || eventB.TenantID != m.f.tenantB || eventA.Audience != principal || eventB.Audience != principal {
		t.Fatal("both deliveries must route to the same pool receiver")
	}
	for _, p := range []events.Pointer{eventA, eventB} {
		if err := d.Finish(ctx, p, true); err != nil {
			t.Fatal("confirm pool event publication")
		}
	}
	ticket, _, ready, _, err := jobs.EventTicket(ctx, m.db, eventA.TenantID, eventA.EventID,
		eventA.BodyHash, eventA.ConsumerID, eventA.Generation, eventA.LeaseToken)
	if err != nil || !ready {
		t.Fatal("resolve tenant A event ticket")
	}
	tx := m21Begin(t, conn, sql.LevelReadCommitted)
	var bound bool
	if err = tx.QueryRow(`SELECT control.bind_worker_job($1::uuid,$2::uuid,'event',$3,$4::uuid,$5)`,
		eventA.TenantID, eventA.EventID, eventA.Generation, eventA.LeaseToken, ticket.ReleaseHash()).Scan(&bound); err != nil || !bound {
		t.Fatal("bind tenant A event")
	}
	m21ResolveActor(t, tx, eventA.EventID, m.f.alice)
	for _, tc := range []struct {
		p events.Pointer
		n int
	}{{eventA, 1}, {eventB, 0}} {
		var n int
		if err = tx.QueryRow(`SELECT count(*) FROM runtime.event_envelopes WHERE tenant_id=$1 AND id=$2`, tc.p.TenantID, tc.p.EventID).Scan(&n); err != nil || n != tc.n {
			t.Fatalf("event visible=%d want=%d", n, tc.n)
		}
	}
	if _, err = tx.Exec(`INSERT INTO runtime.event_inbox(tenant_id,consumer_id,event_id,body_hash) VALUES($1,$2,$3,$4)`,
		eventB.TenantID, eventB.ConsumerID, eventB.EventID, eventB.BodyHash); m21SQLState(err) != "42501" {
		t.Fatal("other tenant's event receipt was not rejected by RLS")
	}
	_ = tx.Rollback()
	consumer := m8Consumer(m.db)
	held, err := m.f.operator.Begin()
	if err != nil {
		t.Fatal("assignment contention fixture")
	}
	defer held.Rollback()
	if _, err = held.Exec(`SELECT 1 FROM control.worker_principals WHERE tenant_id=$1 AND role_name=$2 FOR UPDATE`, eventA.TenantID, principal); err != nil {
		t.Fatal("lock the active assignment")
	}
	raw, err := eventA.Bytes()
	if err != nil {
		t.Fatal("marshal issued event pointer")
	}
	ack := &m8AckTransport{}
	err = consumer.Handle(ctx, ack, events.Message{ID: "pool-event", Body: raw})
	if !errors.Is(err, events.ErrDelivery) || ack.ack != 0 {
		t.Fatal("temporary assignment contention must leave the pointer pending")
	}
	if err = held.Rollback(); err != nil {
		t.Fatal("release the active assignment")
	}
	for _, p := range []events.Pointer{eventA, eventB} {
		for range 2 {
			if err = consumer.Consume(ctx, p); err != nil {
				t.Fatal("pooled event consumption or duplicate resolution failed")
			}
		}
		m8AssertCounts(t, m.f.operator, p.TenantID, 1)
	}
}

func TestM21Fairness(t *testing.T) {
	for _, burst := range []int{1, 2} {
		t.Run("burst-"+strconv.Itoa(burst), func(t *testing.T) {
			m := m9Setup(t, nil)
			m21Configure(t, m.f.operator, burst)
			m21Assign(t, m.f.operator, m.f.tenantA, true)
			for i := range 8 {
				key := "flood-" + strconv.Itoa(i)
				m.start(t, key)
				m5Create(t, m.handler, m.entity, m.token, key)
			}
			d := events.Dispatcher{DB: m.worker.dispatcher}
			if m21WorkflowClaim(t, m, false).Ticket.TenantID() != m.f.tenantA ||
				m21WorkflowClaim(t, m, true).Ticket.TenantID() != m.f.tenantA ||
				m8Claim(t, d).TenantID != m.f.tenantA {
				t.Fatal("sole eligible tenant must be scheduled")
			}
			b := m21StartB(t, m)
			m21Assign(t, m.f.operator, m.f.tenantB, true)
			for i := 1; i < burst; i++ {
				if m21WorkflowClaim(t, m, false).Ticket.TenantID() != m.f.tenantA ||
					m8Claim(t, d).TenantID != m.f.tenantA {
					t.Fatal("eligible tenant did not finish its configured turn")
				}
			}
			// Issue an extra A offer after B so that A and B are both eligible
			// when testing the independent pickup lane.
			if m21WorkflowClaim(t, m, false).Ticket.JobID() != b.ID || m8Claim(t, d).TenantID != m.f.tenantB {
				t.Fatal("older A backlog prevented B dispatch")
			}
			if m21WorkflowClaim(t, m, false).Ticket.TenantID() != m.f.tenantA {
				t.Fatal("B's empty queue prevented continued A dispatch")
			}
			for i := 1; i < burst; i++ {
				if m21WorkflowClaim(t, m, true).Ticket.TenantID() != m.f.tenantA {
					t.Fatal("pickup did not honor the configured burst")
				}
			}
			if m21WorkflowClaim(t, m, true).Ticket.JobID() != b.ID {
				t.Fatal("A offers prevented B pickup")
			}
		})
	}
}

func TestM21TenantTurnPolicy(t *testing.T) {
	m8Database(t)
	f := newIAM(t)
	const (
		a = "b38cb7f6-6fce-431f-b11e-ad07d92ad911"
		b = "d4050506-0d30-48f7-af59-e1cb8725b6cf"
	)
	for _, tc := range []struct {
		candidate string
		previous  any
		used      int
		burst     int
		want      int
	}{
		{a, nil, 0, 1, 1},
		{a, a, 1, 2, 0},
		{a, a, 2, 2, 2},
		{b, a, 1, 2, 1},
		{a, b, 1, 2, 2},
	} {
		var got int
		err := f.operator.QueryRow(`SELECT control.worker_pool_order($1::uuid,$2::uuid,$3,$4)`,
			tc.candidate, tc.previous, tc.used, tc.burst).Scan(&got)
		if err != nil || got != tc.want {
			t.Fatalf("scheduler order=%d want=%d: %s", got, tc.want, m21SQLState(err))
		}
	}
}

func TestM21RemovalFencesOutstandingTickets(t *testing.T) {
	m := m9Setup(t, nil)
	m21Configure(t, m.f.operator, 1)
	m21Assign(t, m.f.operator, m.f.tenantA, true)
	m.start(t, "offered-before-removal")
	offered := m21WorkflowClaim(t, m, false)
	ctx := context.Background()
	dispatch := events.Dispatcher{DB: m.worker.dispatcher}
	oldEvent := m8Claim(t, dispatch)
	if err := dispatch.Finish(ctx, oldEvent, true); err != nil {
		t.Fatal("confirm pre-removal event publication")
	}
	stale := m.start(t, "runnable-before-removal")
	m5Create(t, m.handler, m.entity, m.token, "Pending before removal")
	const generationQuery = `SELECT generation FROM control.workflow_jobs WHERE tenant_id=$1 AND id=$2`
	var initialGeneration int64
	if err := m.f.operator.QueryRow(generationQuery, m.f.tenantA, stale.ID).Scan(&initialGeneration); err != nil {
		t.Fatal("read the queued job's pre-removal generation")
	}
	conn, err := m.db.Conn(ctx)
	if err != nil {
		t.Fatal("dedicated worker connection")
	}
	t.Cleanup(func() { _ = conn.Close() })
	bound := m21Begin(t, conn, sql.LevelRepeatableRead)
	m21RequireWorkflowBind(t, bound, offered, true)
	if err = m21Operator(t, m.f.operator, `SELECT 1 FROM control.worker_principals WHERE role_name=$1 AND tenant_id=$2 FOR UPDATE NOWAIT`,
		m21Principal, m.f.tenantA); m21SQLState(err) != "55P03" {
		t.Fatal("an operator cannot take the removal lock while a worker is bound")
	}
	if err = bound.Rollback(); err != nil {
		t.Fatal("drain the pre-removal transaction")
	}
	snapshot := m21Begin(t, conn, sql.LevelRepeatableRead)
	var initialized bool
	if err = snapshot.QueryRow(`SELECT control.worker_principal()`).Scan(&initialized); err != nil || !initialized {
		t.Fatal("establish a pre-removal snapshot")
	}
	m21Assign(t, m.f.operator, m.f.tenantA, false)
	if _, err = snapshot.Exec(`SAVEPOINT route_resolution`); err != nil {
		t.Fatal("event routing snapshot probe setup")
	}
	var ready bool
	err = snapshot.QueryRow(`SELECT ready FROM control.resolve_event_v2($1::uuid,$2::uuid,$3,$4,$5,$6::uuid)`,
		oldEvent.TenantID, oldEvent.EventID, oldEvent.BodyHash, oldEvent.ConsumerID, oldEvent.Generation, oldEvent.LeaseToken).Scan(&ready)
	if ready || (!errors.Is(err, sql.ErrNoRows) && m21SQLState(err) != "40001") {
		t.Fatalf("removed tenant was returned from an old event routing snapshot: %s", m21SQLState(err))
	}
	if _, err = snapshot.Exec(`ROLLBACK TO SAVEPOINT route_resolution`); err != nil {
		t.Fatal("rollback routing snapshot probe")
	}
	if _, err = snapshot.Exec(`RELEASE SAVEPOINT route_resolution`); err != nil {
		t.Fatal("release routing probe savepoint")
	}
	if ok, err := bindM9R(snapshot, offered); ok || m21SQLState(err) != "40001" {
		t.Fatalf("stale snapshot did not hit the assignment fence: %s", m21SQLState(err))
	}
	_ = snapshot.Rollback()

	b := m21StartB(t, m)
	m21Assign(t, m.f.operator, m.f.tenantB, true)
	if l := m21WorkflowClaim(t, m, false); l.Ticket.JobID() != b.ID {
		t.Fatal("removed tenant was still eligible for dispatch")
	}
	if l := m21WorkflowClaim(t, m, true); l.Ticket.JobID() != b.ID {
		t.Fatal("worker still picked up a removed tenant's outstanding offer")
	}
	if p := m8Claim(t, dispatch); p.TenantID != m.f.tenantB {
		t.Fatal("dispatcher leased a removed tenant's pending delivery")
	}
	if _, found, err := jobs.ClaimWorkflow(ctx, m.worker.dispatcher, uuid(t)); err != nil || found {
		t.Fatal("removed tenant's runnable job should remain queued")
	}
	var generation int64
	if err = m.f.operator.QueryRow(generationQuery, m.f.tenantA, stale.ID).
		Scan(&generation); err != nil || generation != initialGeneration {
		t.Fatal("removed tenant consumed a workflow generation")
	}
	consumer := m8Consumer(m.db)
	if err = consumer.Consume(ctx, oldEvent); !errors.Is(err, events.ErrUnroutable) {
		t.Fatal("removed tenant's event ticket was still usable")
	}
	tx := m21Begin(t, conn, sql.LevelRepeatableRead)
	m21RequireWorkflowBind(t, tx, offered, false)
	_ = tx.Rollback()
	m21Assign(t, m.f.operator, m.f.tenantA, true)
	tx = m21Begin(t, conn, sql.LevelRepeatableRead)
	m21RequireWorkflowBind(t, tx, offered, false)
	_ = tx.Rollback()
	if err = consumer.Consume(ctx, oldEvent); !errors.Is(err, events.ErrUnroutable) {
		t.Fatal("re-enrollment revived an old delivery capability")
	}
	m8AssertCounts(t, m.f.operator, m.f.tenantA, 0)
}

func TestM21MigrationPreservesLegacyAssignment(t *testing.T) {
	m8DatabaseAt(t, 107)
	ctx := context.Background()
	f, h, entity, token, _ := m5Fixture(t)
	m5Create(t, h, entity, token, "Pre-cutover event")
	dispatcher, worker := m8Roles(t)
	d := events.Dispatcher{DB: dispatcher}
	old := m8Claim(t, d)
	if err := d.Finish(ctx, old, true); err != nil {
		t.Fatal("legacy dispatcher must issue a published event on migration 107")
	}
	p, err := goose.NewProvider(goose.DialectPostgres, f.operator, migrations.Files, goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal("migration provider")
	}
	hold, err := f.operator.Begin()
	if err != nil {
		t.Fatal("migration blocker transaction")
	}
	defer hold.Rollback()
	if _, err = hold.Exec(`LOCK TABLE control.worker_context IN ACCESS SHARE MODE`); err != nil {
		t.Fatal("establish migration blocker")
	}
	if _, err = p.UpTo(ctx, 108); m21SQLState(err) != "55P03" {
		t.Fatalf("migration did not refuse an active reader: %s", m21SQLState(err))
	}
	if err = hold.Rollback(); err != nil {
		t.Fatal("drain migration blocker")
	}
	if _, err = p.UpTo(ctx, 108); err != nil {
		t.Fatalf("apply migration after drain: %s", m21SQLState(err))
	}
	var found string
	var active, pooled bool
	var epoch int
	if err = f.operator.QueryRow(`SELECT tenant_id::text,active,pool_member,assignment_epoch FROM control.worker_principals WHERE role_name=$1`,
		m21Principal).Scan(&found, &active, &pooled, &epoch); err != nil || found != f.tenantA || !active || pooled || epoch != 1 {
		t.Fatal("legacy assignment did not survive the migration")
	}
	if err = m8Consumer(worker).Consume(ctx, old); err != nil {
		t.Fatal("existing published capability did not survive migration")
	}
	m8AssertCounts(t, f.operator, f.tenantA, 1)
}

func TestM21PoolRedisDelivery(t *testing.T) {
	m := m9Setup(t, nil)
	m21StartB(t, m)
	worker := m9RSecondPrincipal(t, m)
	var principal string
	if err := worker.QueryRow(`SELECT session_user`).Scan(&principal); err != nil || principal == m21Principal {
		t.Fatal("independent pool login unavailable")
	}
	m21Configure(t, m.f.operator, 1)
	m21Assign(t, m.f.operator, m.f.tenantA, false)
	for _, tenant := range []string{m.f.tenantA, m.f.tenantB} {
		if err := m21Operator(t, m.f.operator, `SELECT control.assign_worker_pool_member($1,$2::uuid,true)`, principal, tenant); err != nil {
			t.Fatal("named receiver pool enrollment failed")
		}
	}
	receiver, receiverURL := m9RBrokerBinding(t, worker)
	sender, err := events.OpenRedis(os.Getenv("EVENT_SENDER_REDIS_URL"), "framework_dispatcher")
	if err != nil {
		t.Fatal("separate sender unavailable")
	}
	defer sender.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	d := events.Dispatcher{DB: m.worker.dispatcher, Transport: sender}
	c := m8Consumer(worker)
	for range 2 {
		if found, err := d.Once(ctx); err != nil || !found {
			t.Fatal("pool delivery was not published")
		}
		message, err := receiver.Read(ctx)
		if err != nil || message.ID == "" {
			t.Fatal("pool receiver did not get the published message")
		}
		if err = c.Handle(ctx, receiver, message); err != nil {
			t.Fatal("pool receipt did not commit and ACK")
		}
	}
	m8AssertCounts(t, m.f.operator, m.f.tenantA, 1)
	m8AssertCounts(t, m.f.operator, m.f.tenantB, 1)
	otherPrincipal := "m21_other_" + strings.ReplaceAll(uuid(t), "-", "")
	operator := m8Redis(t, "EVENT_OPERATOR_REDIS_URL")
	t.Cleanup(func() { _ = operator.Del(context.Background(), events.StreamPrefix+otherPrincipal).Err() })
	otherStream, err := events.OpenRedis(receiverURL, otherPrincipal)
	if err != nil {
		t.Fatal("cross-stream ACL fixture")
	}
	defer otherStream.Close()
	if _, err = otherStream.Read(ctx); !errors.Is(err, events.ErrDelivery) {
		t.Fatal("pool receiver unexpectedly has access to another audience stream")
	}
}
