//go:build integration

package integration

// M15 operations (ADR073) against PostgreSQL: tenant residency terms (operator CAS, tenant
// RLS, runtime write denial), the AI route's residency refusal at admission, and governed
// audit retention (archive then delete, digest check, legal hold, floor, ledger chain, and
// the append-only triggers for every other path). These tests compile on every machine but
// need the integration database; they were NOT RUN when they were written.

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/ai"
	"github.com/Karthikeyan49/Framwork/internal/audit"
	"github.com/Karthikeyan49/Framwork/internal/metadata"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
)

func m15OperatorTx(t *testing.T, operator *sql.DB, fn func(context.Context, *sql.Tx) error) error {
	t.Helper()
	ctx := context.Background()
	tx, err := operator.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err = fn(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

func TestM15ResidencyOperatorTermsAndTenantRLS(t *testing.T) {
	e := m12Setup(t)
	set := func(tenantID string, expected int64, terms tenant.ResidencyTerms) (tenant.Residency, bool, error) {
		var r tenant.Residency
		var changed bool
		err := m15OperatorTx(t, e.f.operator, func(ctx context.Context, tx *sql.Tx) error {
			var err error
			r, changed, err = (tenant.Store{}).SetResidency(ctx, tx, tenantID, expected, terms, "TICKET-1")
			return err
		})
		return r, changed, err
	}
	eu := tenant.ResidencyTerms{HomeRegion: "eu-west-1"}
	r, changed, err := set(e.f.tenantA, 0, eu)
	if err != nil || !changed || r.Revision != 1 || r.HomeRegion != "eu-west-1" || r.AICrossRegion {
		t.Fatalf("create: %+v %v %v", r, changed, err)
	}
	if r, changed, err = set(e.f.tenantA, 1, eu); err != nil || changed || r.Revision != 1 {
		t.Fatalf("repeat is not an unchanged success: %+v %v %v", r, changed, err)
	}
	if _, _, err = set(e.f.tenantA, 0, tenant.ResidencyTerms{HomeRegion: "us-east-1"}); !errors.Is(err, tenant.ErrResidencyConflict) {
		t.Fatal("stale revision accepted", err)
	}
	if _, _, err = set(e.f.tenantA, 1, tenant.ResidencyTerms{HomeRegion: "EU"}); !errors.Is(err, tenant.ErrResidencyInput) {
		t.Fatal("invalid region accepted", err)
	}
	if _, _, err = set(e.f.tenantB, 0, tenant.ResidencyTerms{HomeRegion: "us-east-1", AICrossRegion: true}); err != nil {
		t.Fatal("tenant B terms", err)
	}
	// The runtime reads only its own tenant's row and cannot write any.
	err = e.run(e.f.aliceSubject, func(ctx context.Context, q postgres.Executor, a tenant.Access) error {
		got, found, err := (tenant.Store{}).Residency(ctx, q, a)
		if err != nil || !found || got.HomeRegion != "eu-west-1" {
			t.Fatalf("own residency: %+v %v %v", got, found, err)
		}
		var visible int
		if err = q.QueryRowContext(ctx, `SELECT count(*) FROM control.tenant_residency`).Scan(&visible); err != nil || visible != 1 {
			t.Fatalf("tenant sees %d residency rows (%v)", visible, err)
		}
		if ai.ResidencyDecision("us-east-1", got, found) == nil || ai.ResidencyDecision("", got, found) == nil || ai.ResidencyDecision("eu-west-1", got, found) != nil {
			t.Fatal("residency decision over the stored terms")
		}
		_, err = q.ExecContext(ctx, `UPDATE control.tenant_residency SET ai_cross_region=true WHERE tenant_id=$1`, a.TenantID())
		if sqlState(err) != "42501" {
			t.Fatal("runtime changed residency", err)
		}
		return errors.New("rollback")
	})
	if err == nil || err.Error() != "rollback" {
		t.Fatal(err)
	}
}

// The AI route refuses before anything is reserved when the provider region is outside the
// tenant's home region; a tenant without terms, a tenant that allows cross-region processing
// and a provider in the home region all proceed (negative controls).
func TestM15AIResidencyRefusedAtAdmission(t *testing.T) {
	e := m14Setup(t, m14Options{})
	e.svc.ProviderRegion = "us-east-1"
	e.draft("500")
	label := func(id, text string) ai.ScriptStep {
		return e.answerFor(1, func(doc metadata.Document) []byte { return labelPatch(t, doc, id, text) })
	}
	e.provider.Push(label("entity.order", "Order one"))
	e.proposal(e.propose(e.alice, "Rename the order entity."), 201)

	e.operatorExec("residency", `INSERT INTO control.tenant_residency(tenant_id,home_region,ai_cross_region,revision,changed_by) VALUES($1,'eu-west-1',false,1,'TICKET-2')`, e.f.tenantA)
	rows := e.proposalRows()
	w := e.propose(e.alice, "Rename the order entity again.")
	if r := m13Decode(w); w.Code != 403 || r.Code != "ai_residency_denied" {
		t.Fatal("out-of-region provider admitted", w.Code, w.Body.String())
	}
	if e.proposalRows() != rows {
		t.Fatal("a refused proposal stored a row or reserved budget")
	}

	e.operatorExec("allow", `UPDATE control.tenant_residency SET ai_cross_region=true,revision=2 WHERE tenant_id=$1`, e.f.tenantA)
	e.provider.Push(label("entity.order", "Order two"))
	e.proposal(e.propose(e.alice, "Rename the order entity a third time."), 201)

	e.operatorExec("deny", `UPDATE control.tenant_residency SET ai_cross_region=false,revision=3 WHERE tenant_id=$1`, e.f.tenantA)
	e.svc.ProviderRegion = "eu-west-1"
	e.provider.Push(label("entity.order", "Order three"))
	e.proposal(e.propose(e.alice, "Rename the order entity a fourth time."), 201)
}

func m15InsertAudit(t *testing.T, operator *sql.DB, tenantID string, age time.Duration, action string) {
	t.Helper()
	if _, err := operator.Exec(`INSERT INTO audit.entries(tenant_id,action,resource,allowed,decision_id,policy_version,request_id,trace_id,occurred_at)
		VALUES($1,$2,'test',true,'','test','','',clock_timestamp()-make_interval(secs=>$3::float8))`, tenantID, action, age.Seconds()); err != nil {
		t.Fatal("audit fixture", err)
	}
}

func m15AuditCount(t *testing.T, operator *sql.DB, tenantID string) int {
	t.Helper()
	var n int
	if err := operator.QueryRow(`SELECT count(*) FROM audit.entries WHERE tenant_id=$1`, tenantID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestM15AuditRetentionArchivesThenDeletesOnlyTheArchivedBatch(t *testing.T) {
	e := m12Setup(t)
	op, tenantID, dir := e.f.operator, e.f.tenantA, t.TempDir()
	day := 24 * time.Hour
	for i := 0; i < 5; i++ {
		m15InsertAudit(t, op, tenantID, 800*day+time.Duration(i)*time.Minute, "test.old")
	}
	m15InsertAudit(t, op, tenantID, 10*day, "test.recent")
	m15InsertAudit(t, op, e.f.tenantB, 900*day, "test.other_tenant")
	total := m15AuditCount(t, op, tenantID)
	plan := func(limit int) (audit.RetentionPlan, error) {
		var p audit.RetentionPlan
		var planErr error
		_ = m15OperatorTx(t, op, func(ctx context.Context, tx *sql.Tx) error {
			p, planErr = audit.PlanRetention(ctx, tx, tenantID, limit)
			return nil
		})
		return p, planErr
	}
	apply := func(m audit.ArchiveManifest) (audit.AppliedRun, error) {
		var run audit.AppliedRun
		err := m15OperatorTx(t, op, func(ctx context.Context, tx *sql.Tx) error {
			var err error
			run, err = audit.ApplyRetention(ctx, tx, m, "TICKET-3")
			return err
		})
		return run, err
	}
	setPolicy := func(expected int64, terms audit.RetentionTerms) {
		if err := m15OperatorTx(t, op, func(ctx context.Context, tx *sql.Tx) error {
			_, _, err := audit.SetRetention(ctx, tx, tenantID, expected, terms, "TICKET-3")
			return err
		}); err != nil {
			t.Fatal("policy", err)
		}
	}

	if _, err := plan(3); !errors.Is(err, audit.ErrRetentionNoPolicy) {
		t.Fatal("a tenant without a policy was planned", err)
	}
	if err := m15OperatorTx(t, op, func(ctx context.Context, tx *sql.Tx) error {
		_, _, err := audit.SetRetention(ctx, tx, tenantID, 0, audit.RetentionTerms{Days: 30}, "TICKET-3")
		return err
	}); !errors.Is(err, audit.ErrRetentionInput) {
		t.Fatal("a policy under the 365-day floor was accepted", err)
	}
	setPolicy(0, audit.RetentionTerms{Days: 365, LegalHold: true})
	held, err := plan(3)
	if !errors.Is(err, audit.ErrLegalHold) {
		t.Fatal("legal hold did not stop the plan", err)
	}
	setPolicy(1, audit.RetentionTerms{Days: 365})
	p, err := plan(3)
	if err != nil || p.Count() != 3 || p.Seq != 1 || p.PreviousRunHash != "" {
		t.Fatalf("first plan: %+v %v", p, err)
	}
	m, err := audit.WriteArchive(t.TempDir(), p)
	if err != nil {
		t.Fatal("archive", err)
	}

	// A legal hold set after planning still stops the delete inside the port.
	setPolicy(2, audit.RetentionTerms{Days: 365, LegalHold: true})
	if _, err = apply(m); !errors.Is(err, audit.ErrLegalHold) {
		t.Fatal("legal hold did not stop the port", err, held.PolicyRevision)
	}
	setPolicy(3, audit.RetentionTerms{Days: 365})
	if _, err = apply(m); !errors.Is(err, audit.ErrArchiveMismatch) {
		t.Fatal("an archive from the previous policy revision was accepted", err)
	}
	p, err = plan(3)
	if err != nil {
		t.Fatal("replan under current policy", err)
	}
	m, err = audit.WriteArchive(dir, p)
	if err != nil {
		t.Fatal("archive under current policy", err)
	}

	// The port recomputes the digest: a manifest that does not match the rows is refused.
	forged := m
	forged.ArchiveSHA256 = strings.Repeat("0", 64)
	if _, err = apply(forged); !errors.Is(err, audit.ErrArchiveMismatch) {
		t.Fatal("a forged archive digest was accepted", err)
	}
	short := m
	short.EntryCount = 2
	if _, err = apply(short); !errors.Is(err, audit.ErrArchiveMismatch) {
		t.Fatal("a short count was accepted", err)
	}
	if m15AuditCount(t, op, tenantID) != total {
		t.Fatal("a refused run deleted evidence")
	}

	run, err := apply(m)
	if err != nil || run.Deleted != 3 || run.RunHash != m.RunHash {
		t.Fatalf("apply: %+v %v", run, err)
	}
	if m15AuditCount(t, op, tenantID) != total-3 {
		t.Fatal("apply did not delete exactly the archived batch")
	}
	if _, err = apply(m); !errors.Is(err, audit.ErrRetentionSequence) {
		t.Fatal("a replayed manifest was accepted", err)
	}

	// Every other path stays append-only, for the operator and for the definer role alike.
	for name, statement := range map[string]string{
		"operator delete":   `DELETE FROM audit.entries WHERE tenant_id=$1`,
		"operator update":   `UPDATE audit.entries SET action='x' WHERE tenant_id=$1`,
		"owner role delete": `DELETE FROM audit.entries WHERE tenant_id=$1 /* as framework_schema_owner */`,
		"ledger update":     `UPDATE audit.retention_runs SET entry_count=1 WHERE tenant_id=$1`,
	} {
		err := m15OperatorTx(t, op, func(ctx context.Context, tx *sql.Tx) error {
			if strings.Contains(statement, "framework_schema_owner") {
				if _, err := tx.ExecContext(ctx, `SET LOCAL ROLE framework_schema_owner`); err != nil {
					t.Fatal("operator cannot assume the definer role", err)
				}
			}
			_, err := tx.ExecContext(ctx, statement, tenantID)
			return err
		})
		if err == nil {
			t.Fatalf("%s succeeded", name)
		}
	}
	err = e.run(e.f.aliceSubject, func(ctx context.Context, q postgres.Executor, a tenant.Access) error {
		_, err := q.ExecContext(ctx, `SELECT * FROM audit.apply_retention($1::uuid,2,clock_timestamp(),clock_timestamp()-interval '1 day',gen_random_uuid(),1,$2,'x')`, a.TenantID(), strings.Repeat("a", 64))
		return err
	})
	if sqlState(err) != "42501" {
		t.Fatal("the runtime executed the retention port", err)
	}

	// The next batch chains to the first and leaves the recent entry and other tenants alone.
	p2, err := plan(100)
	if err != nil || p2.Count() != 2 || p2.Seq != 2 || p2.PreviousRunHash != run.RunHash {
		t.Fatalf("second plan: %+v %v", p2, err)
	}
	m2, err := audit.WriteArchive(dir, p2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = apply(m2); err != nil {
		t.Fatal("second apply", err)
	}
	if _, err = plan(100); !errors.Is(err, audit.ErrNothingToPrune) {
		t.Fatal("entries younger than the policy were planned", err)
	}
	var recent, other int
	if err = op.QueryRow(`SELECT count(*) FILTER (WHERE tenant_id=$1 AND action='test.recent'),count(*) FILTER (WHERE tenant_id=$2 AND action='test.other_tenant') FROM audit.entries`, tenantID, e.f.tenantB).Scan(&recent, &other); err != nil || recent != 1 || other != 1 {
		t.Fatalf("recent %d other tenant %d %v", recent, other, err)
	}
	var runs int
	var chained bool
	if err = op.QueryRow(`SELECT count(*),bool_and(r.previous_run_hash=coalesce(p.run_hash,'')) FROM audit.retention_runs r
		LEFT JOIN audit.retention_runs p ON p.tenant_id=r.tenant_id AND p.seq=r.seq-1 WHERE r.tenant_id=$1`, tenantID).Scan(&runs, &chained); err != nil || runs != 2 || !chained {
		t.Fatalf("ledger: %d runs chained=%v %v", runs, chained, err)
	}

	// The archives verify offline; a changed byte is reported.
	check, err := audit.VerifyArchives(dir)
	if err != nil || check.Archives != 2 || check.Entries != 5 || len(check.Problems) != 0 {
		t.Fatalf("verify: %+v %v", check, err)
	}
	ctx := context.Background()
	if check, err = audit.VerifyCommittedArchives(ctx, op, dir, tenantID); err != nil || len(check.Problems) != 0 {
		t.Fatal("complete archive chain did not match the committed ledger")
	}
	last := filepath.Join(dir, m2.ArchiveFile+".manifest.json")
	if err = os.Rename(last, last+".saved"); err != nil {
		t.Fatal(err)
	}
	if check, err = audit.VerifyCommittedArchives(ctx, op, dir, tenantID); err != nil || len(check.Problems) == 0 {
		t.Fatal("missing archive tail was accepted against the committed ledger")
	}
	if err = os.Rename(last+".saved", last); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, m.ArchiveFile)
	raw, _ := os.ReadFile(path)
	raw[len(raw)/2] ^= 1
	if err = os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if check, _ = audit.VerifyArchives(dir); len(check.Problems) == 0 {
		t.Fatal("a tampered archive verified")
	}
}
