//go:build integration && drdrill

package integration

// M15 backup and restore drill (ADR073), driven by `make dr-drill` (scripts/dr-drill.sh run),
// which has already switched WAL archiving on and taken the encrypted base backup. This test
// seeds a real release flow after the backup (so the restore must replay archived WAL), makes
// the seed durable in the archive, writes heartbeats to measure the RPO, calls the script's
// restore phase (fresh stack, PITR, fingerprints, migrate checks) and then runs an application
// smoke against the restored database with the real API handler. It writes drill.json for the
// report. It needs Docker and PostgreSQL and was NOT RUN when it was written.

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/audit"
	"github.com/Karthikeyan49/Framwork/internal/dr"
	"github.com/Karthikeyan49/Framwork/internal/events"
	"github.com/Karthikeyan49/Framwork/internal/platform/access"
	"github.com/Karthikeyan49/Framwork/internal/platform/httpserver"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/policy"
	"github.com/jackc/pgx/v5"
)

func m15DrillPhase(t *testing.T, script string, args ...string) {
	t.Helper()
	cmd := exec.Command("sh", append([]string{script}, args...)...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("dr-drill.sh %v failed: %v", args, err)
	}
}

// m15Target binds the effective driver configuration and the connected database
// to the Compose instance witnessed over its local socket.
func m15Target(t *testing.T, u *url.URL, port uint16, database, role, witness string) *sql.DB {
	t.Helper()
	binding, err := pgx.ParseConfig(u.String())
	if err != nil || binding.Host != "127.0.0.1" || binding.Port != port ||
		binding.Database != database || binding.User != role {
		t.Fatal("unexpected effective drill database target")
	}
	for _, fallback := range binding.Fallbacks {
		if fallback.Host != binding.Host || fallback.Port != binding.Port {
			t.Fatal("unexpected drill database fallback")
		}
	}
	db, err := postgres.Open(u.String())
	if err != nil {
		t.Fatal("drill database configuration invalid")
	}
	t.Cleanup(func() { db.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var actual, login, current, start string
	err = db.QueryRowContext(ctx, `SELECT current_database(),session_user,current_user,
		((extract(epoch FROM pg_postmaster_start_time()) * 1000000)::bigint)::text`).
		Scan(&actual, &login, &current, &start)
	if err != nil || actual != database || login != role || current != role || start != witness {
		t.Fatal("unexpected connected drill database identity")
	}
	return db
}

func m15URL(t *testing.T, key string) *url.URL {
	t.Helper()
	u, err := url.Parse(os.Getenv(key))
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") ||
		(u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") || u.User == nil {
		t.Fatal("local " + key + " required")
	}
	for key := range u.Query() {
		if key != "sslmode" {
			t.Fatal("drill database URL accepts only the sslmode option")
		}
	}
	u.Host = net.JoinHostPort("127.0.0.1", u.Port())
	return u
}

func m15ReadEvidence(t *testing.T, dir, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil || len(raw) == 0 {
		t.Fatal("missing drill evidence: " + name)
	}
	return strings.TrimSpace(string(raw))
}

func m15Migrate(t *testing.T, dir, script, dsn string) {
	t.Helper()
	timings, err := os.OpenFile(filepath.Join(dir, "timings.env"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal("cannot open migration evidence")
	}
	defer timings.Close()
	for _, step := range []string{"status", "up"} {
		cmd := exec.Command("sh", "./scripts/go.sh", "run", "-p", "1", "./cmd/migrate", step)
		cmd.Dir = filepath.Dir(filepath.Dir(script))
		cmd.Env = append(os.Environ(), "MIGRATION_DATABASE_URL="+dsn)
		out, err := cmd.CombinedOutput()
		ok := err == nil && len(out) > 0
		if step == "status" {
			ok = ok && !strings.Contains(strings.ToLower(string(out)), " pending")
		} else {
			ok = ok && strings.TrimSpace(string(out)) == "applied 0 migration(s)"
		}
		if _, err = fmt.Fprintf(timings, "check_migrate_%s=%s\n", step, map[bool]string{true: "PASS", false: "FAIL"}[ok]); err != nil {
			t.Fatal("cannot write migration evidence")
		}
		if !ok {
			t.Fatalf("migration %s check failed", step)
		}
	}
}

func m15Epoch(t *testing.T, db *sql.DB) float64 {
	t.Helper()
	var at float64
	if err := db.QueryRow(`SELECT extract(epoch FROM clock_timestamp())::float8`).Scan(&at); err != nil {
		t.Fatal(err)
	}
	return at
}

func TestM15DRDrill(t *testing.T) {
	script, dir := os.Getenv("DR_DRILL_SCRIPT"), os.Getenv("DR_DRILL_DIR")
	if script == "" || dir == "" {
		t.Fatal("run this test through make dr-drill (scripts/dr-drill.sh run)")
	}
	heartbeat := 150 * time.Second
	if v := os.Getenv("DR_HEARTBEAT_SECONDS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 10 || n > 3600 {
			t.Fatal("DR_HEARTBEAT_SECONDS must be 10 to 3600")
		}
		heartbeat = time.Duration(n) * time.Second
	}
	region := os.Getenv("DR_BACKUP_REGION")
	if region == "" {
		region = os.Getenv("DEPLOYMENT_REGION")
	}
	if region == "" {
		region = "local"
	}

	sourceID := m15ReadEvidence(t, dir, "source-start-id")
	for key, role := range map[string]string{
		"DATABASE_URL": "framework_app", "MIGRATION_DATABASE_URL": "framework_migrator",
		"WORKER_DATABASE_URL": "framework_worker", "DISPATCHER_DATABASE_URL": "framework_dispatcher",
	} {
		u := m15URL(t, key)
		m15Target(t, u, 5432, "framework", role, sourceID)
		t.Setenv(key, u.String())
	}
	adminURL := m15URL(t, "DATABASE_URL")
	adminURL.User = url.UserPassword("postgres", os.Getenv("POSTGRES_PASSWORD"))
	m15Target(t, adminURL, 5432, "framework", "postgres", sourceID)

	// Seed: a verified HIGH candidate approved and activated through the routes, plus the
	// operator's residency and retention terms for the tenant.
	e := m13Setup(t)
	m13RequireStack(t, e, true)
	hash, _ := e.build("500", nil, e.carol)
	viewOf(t, e.httpApprove(e.dave.token, hash), 201)
	active := m13apiRelease(t, e.httpActivate(e.erin.token, hash, "", 0), 200)
	e.operatorExec("residency", `INSERT INTO control.tenant_residency(tenant_id,home_region,ai_cross_region,revision,changed_by) VALUES($1,$2,false,1,'dr-drill')`, e.f.tenantA, region)
	e.operatorExec("retention", `INSERT INTO control.tenant_audit_retention(tenant_id,retention_days,legal_hold,revision,changed_by) VALUES($1,365,false,1,'dr-drill')`, e.f.tenantA)
	m15InsertAudit(t, e.f.operator, e.f.tenantA, 400*24*time.Hour, "dr.fixture")
	if err := m15OperatorTx(t, e.f.operator, func(ctx context.Context, tx *sql.Tx) error {
		plan, err := audit.PlanRetention(ctx, tx, e.f.tenantA, 1)
		if err != nil {
			return err
		}
		manifest, err := audit.WriteArchive(dir, plan)
		if err != nil {
			return err
		}
		_, err = audit.ApplyRetention(ctx, tx, manifest, "dr-drill")
		return err
	}); err != nil {
		t.Fatal("retained audit chain could not be seeded")
	}

	f, h, base, token, _ := m5Fixture(t)
	m5Create(t, h, base, token, "dr-fixture")
	dispatchDB, workerDB := m8Roles(t)
	dispatch := events.Dispatcher{DB: dispatchDB}
	pointer := m8Claim(t, dispatch)
	ctx := context.Background()
	if err := dispatch.Finish(ctx, pointer, true); err != nil {
		t.Fatal("delivery could not be seeded")
	}
	consumer := m8Consumer(workerDB)
	if err := consumer.Consume(ctx, pointer); err != nil {
		t.Fatal("inbox could not be seeded")
	}
	m8AssertCounts(t, f.operator, f.tenantA, 1)
	m5Create(t, h, base, token, "dr-pending")
	var database string
	if err := e.f.operator.QueryRow(`SELECT current_database()`).Scan(&database); err != nil {
		t.Fatal(err)
	}
	sourceActive := m13apiRelease(t, e.httpActive(e.alice), 200)
	sourceCandidate := viewOf(t, e.httpCandidate(e.viewer, hash), 200)

	// The seed is complete and archived; from here on only the heartbeat table changes, so
	// the fingerprint taken at the disaster equals the one the restore must reproduce.
	m15DrillPhase(t, script, "switch-wal")
	if _, err := e.f.operator.Exec(`CREATE TABLE public.dr_drill_heartbeat(seq integer PRIMARY KEY, at timestamptz NOT NULL DEFAULT clock_timestamp())`); err != nil {
		t.Fatal("heartbeat table", err)
	}
	result := dr.DrillResult{Database: database}
	deadline := time.Now().Add(heartbeat)
	for i := 1; time.Now().Before(deadline); i++ {
		if _, err := e.f.operator.Exec(`INSERT INTO public.dr_drill_heartbeat(seq) VALUES($1)`, i); err != nil {
			t.Fatal("heartbeat", err)
		}
		result.HeartbeatsWritten++
		time.Sleep(2 * time.Second)
	}
	// The disaster: the source is declared lost now; whatever was archived by now is all the
	// restore gets (the open WAL segment is the loss window).
	m15DrillPhase(t, script, "restore", database)
	var err error
	result.DisasterAt, err = strconv.ParseFloat(m15ReadEvidence(t, dir, "disaster-at"), 64)
	if err != nil {
		t.Fatal("invalid disaster timestamp")
	}

	portText := os.Getenv("DR_RESTORE_PORT")
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil || port < 1024 || port == 5432 {
		t.Fatal("invalid restore port")
	}
	operatorURL := m15URL(t, "MIGRATION_DATABASE_URL")
	appURL := m15URL(t, "DATABASE_URL")
	operatorURL.Host, appURL.Host = "127.0.0.1:"+portText, "127.0.0.1:"+portText
	restoreID := m15ReadEvidence(t, dir, "restore-start-id")
	restoredOperator := m15Target(t, operatorURL, uint16(port), database, "framework_migrator", restoreID)
	restoredApp := m15Target(t, appURL, uint16(port), database, "framework_app", restoreID)
	m15Migrate(t, dir, script, operatorURL.String())
	var last sql.NullFloat64
	if err = restoredOperator.QueryRow(`SELECT count(*),extract(epoch FROM max(at))::float8 FROM public.dr_drill_heartbeat`).Scan(&result.HeartbeatsRestored, &last); err != nil {
		t.Fatal("restored heartbeats", err)
	}
	result.LastRestoredHeartbeatAt = last.Float64

	// Application smoke: the real API handler over the restored database, the same tokens.
	api := access.API{DB: restoredApp, Auth: e.f.verifier, Policy: policy.Native{}, Audit: audit.Postgres{}, Registry: m3Registry(t), PreviewEnabled: true, WorkflowsEnabled: true}
	h = httpserver.Handler(httpserver.Options{Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)), Register: api.Register, AllowPOST: api.AcceptsPOST})
	smoke := func(name string, ok bool, detail string) {
		c := dr.Check{Name: name, Result: "PASS", Detail: detail}
		if !ok {
			c.Result = "FAIL"
			t.Errorf("smoke %s failed: %s", name, detail)
		}
		result.Smoke = append(result.Smoke, c)
	}
	var promoted bool
	err = restoredOperator.QueryRow(`SELECT NOT pg_is_in_recovery()`).Scan(&promoted)
	smoke("restored_stack_promoted", err == nil && promoted, "")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	smoke("audit_schema_ready", (audit.Postgres{}).Ready(ctx, restoredApp) == nil, "")
	archiveCheck, err := audit.VerifyCommittedArchives(ctx, restoredOperator, dir, e.f.tenantA)
	smoke("retention_archive_matches_restored_ledger", err == nil && archiveCheck.Archives == 1 && len(archiveCheck.Problems) == 0, "")
	cancel()
	w := m3Call(h, "GET", e.root+"/releases/active", e.fresh(e.people["alice"]).token, 0, nil)
	var restoredActive access.ReleaseView
	okActive := w.Code == 200 && json.Unmarshal(w.Body.Bytes(), &restoredActive) == nil
	smoke("active_release_served_from_stored_ir", okActive && restoredActive.ArtifactHash == sourceActive.ArtifactHash &&
		restoredActive.Generation == sourceActive.Generation && restoredActive.IRHash == sourceActive.IRHash && restoredActive.ArtifactHash == active.ArtifactHash,
		"status "+strconv.Itoa(w.Code))
	w = m3Call(h, "GET", e.root+"/candidates/"+hash, e.fresh(e.people["viewer"]).token, 0, nil)
	var restoredCandidate access.CandidateView
	okCandidate := w.Code == 200 && json.Unmarshal(w.Body.Bytes(), &restoredCandidate) == nil
	smoke("candidate_and_approvals_restored", okCandidate && restoredCandidate.ArtifactHash == sourceCandidate.ArtifactHash &&
		len(restoredCandidate.Approvals) == len(sourceCandidate.Approvals), "status "+strconv.Itoa(w.Code))
	w = m3Call(h, "GET", e.root+"/releases/active", "not-a-token", 0, nil)
	smoke("authentication_still_enforced", w.Code == 401, "status "+strconv.Itoa(w.Code))
	_, err = restoredOperator.Exec(`INSERT INTO public.dr_drill_heartbeat(seq) VALUES(-1)`)
	smoke("restored_stack_accepts_writes", err == nil, "")
	result.SmokeFinishedAt = m15Epoch(t, restoredOperator)

	raw, _ := json.MarshalIndent(result, "", "  ")
	if err = os.WriteFile(filepath.Join(dir, "drill.json"), append(raw, '\n'), 0o600); err != nil {
		t.Fatal("drill.json", err)
	}
	if result.HeartbeatsRestored == 0 || result.DisasterAt-result.LastRestoredHeartbeatAt > dr.RPOObjectiveSeconds {
		t.Errorf("RPO probe: %d of %d heartbeats restored, last %.1fs before the disaster", result.HeartbeatsRestored, result.HeartbeatsWritten, result.DisasterAt-result.LastRestoredHeartbeatAt)
	}
}
