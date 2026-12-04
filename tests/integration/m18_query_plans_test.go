//go:build integration && performance

package integration

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/Karthikeyan49/Framwork/internal/audit"
	"github.com/Karthikeyan49/Framwork/internal/erp/erpdb"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/policy"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// Capture the same SQL and bindings the cold HTTP request generated. Do not
// change planner scan preferences or emit SQL, bindings, or raw plans in logs.
type m18JournalTrace struct {
	statement string
	args      []any
}

func (o *m18JournalTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if strings.Contains(d.SQL, "FROM runtime.erp_journals WHERE tenant_id=$1") && strings.Contains(d.SQL, "ORDER BY created_at DESC,journal_id LIMIT ") {
		o.statement = d.SQL
		o.args = append([]any(nil), d.Args...)
	}
	return ctx
}

func (*m18JournalTrace) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

type m18Plan struct {
	Index   string    `json:"Index Name"`
	Rows    float64   `json:"Actual Rows"`
	Removed float64   `json:"Rows Removed by Filter"`
	Loops   float64   `json:"Actual Loops"`
	Plans   []m18Plan `json:"Plans"`
}

func (p m18Plan) indexVisits(want string) (float64, bool) {
	if p.Index == want {
		return (p.Rows + p.Removed) * p.Loops, true
	}
	for _, child := range p.Plans {
		if visits, found := child.indexVisits(want); found {
			return visits, true
		}
	}
	return 0, false
}

func m18CheckPlan(raw []byte, index string, maxVisits float64) error {
	var result []struct{ Plan m18Plan }
	if json.Unmarshal(raw, &result) != nil || len(result) != 1 {
		return errors.New("invalid M18 plan JSON")
	}
	if visits, found := result[0].Plan.indexVisits(index); !found || visits <= 0 || visits > maxVisits {
		return errors.New("expected M18 index or bounded visits missing")
	}
	return nil
}

func TestM18ColdJournalPlans(t *testing.T) {
	m8Database(t)
	f := newIAM(t)
	scalarReviewTarget(t, f)
	h := m5Handler(t, f, policy.Native{}, audit.Postgres{}, true)
	token := f.token(t, f.aliceSubject, nil)
	root := "/v1/tenants/" + f.tenantA + "/erp"
	m16bSetup(t, h, root, token)
	// Posted history larger than the list limit: a plan that reads all posted rows
	// and sorts them (the posted_date partial index) visits more than 200 rows.
	for range 450 {
		var history erpdb.Journal
		m16bJSON(t, m16aErp(h, "POST", root+"/accounting/journals", token, m16bJournal(uuid(t), "2026-10-01", true,
			m16bL("1100", "debit", "1", "INR"), m16bL("4000", "credit", "1", "INR"))), &history)
	}
	var posted erpdb.Journal
	m16bJSON(t, m16aErp(h, "POST", root+"/accounting/journals", token, m16bJournal(uuid(t), "2026-10-01", true,
		m16bL("1100", "debit", "2", "INR"), m16bL("4000", "credit", "2", "INR"))), &posted)
	for _, fixture := range []struct{ subject, id string }{{f.aliceSubject, f.tenantA}, {f.bobSubject, f.tenantB}} {
		for batch := range 8 {
			scalarSQL(t, m16aWithAccess(t, f, fixture.subject, fixture.id, sql.LevelRepeatableRead, func(ctx context.Context, q postgres.Executor, a tenant.Access) error {
				_, err := q.ExecContext(ctx, `INSERT INTO runtime.erp_journals(tenant_id,request_key,request_hash,status,journal_date,description,base_currency,created_at)
				 SELECT $1,gen_random_uuid(),repeat('a',64),'draft',date '2026-10-01','Synthetic forecast','INR',clock_timestamp()+interval '1 day'+i*interval '1 second'
				 FROM generate_series($2::int,$2::int+749) i`, a.TenantID(), batch*750)
				return err
			}))
		}
	}
	_, err := f.operator.Exec(`ANALYZE runtime.erp_journals`)
	scalarSQL(t, err)
	trace := &m18JournalTrace{}
	cfg, err := pgx.ParseConfig(os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatal("cold-plan driver target unavailable")
	}
	cfg.Tracer = trace
	traced := stdlib.OpenDB(*cfg)
	defer traced.Close()
	var database, role string
	scalarSQL(t, traced.QueryRow(`SELECT current_database(),session_user`).Scan(&database, &role))
	if database != cfg.Database || role != "framework_app" || !strings.HasPrefix(database, "m8_delivery_") {
		t.Fatal("cold-plan connection escaped disposable API target")
	}
	original := f.db
	f.db = traced
	h = m5Handler(t, f, policy.Native{}, audit.Postgres{}, true)
	f.db = original
	for _, spec := range []struct {
		name, suffix, index string
		count               int
	}{
		{"all", "", "erp_journals_recent", 200},
		{"posted", "?status=posted", "erp_journals_status_recent", 200},
	} {
		t.Run(spec.name, func(t *testing.T) {
			trace.statement = ""
			var out struct{ Journals []erpdb.Journal }
			m16bJSON(t, m16aErp(h, "GET", root+"/accounting/journals"+spec.suffix, token, nil), &out)
			if trace.statement == "" || len(out.Journals) != spec.count {
				t.Fatal("journal SQL trace or result cardinality")
			}
			if spec.name == "posted" && out.Journals[0].JournalID != posted.JournalID {
				t.Fatal("status filter excluded the intended historical journal")
			}
			for _, j := range out.Journals {
				if spec.name == "posted" && j.Status != "posted" {
					t.Fatal("status filter returned a draft journal")
				}
			}
			scalarSQL(t, m16aWithAccess(t, f, f.aliceSubject, f.tenantA, sql.LevelRepeatableRead, func(ctx context.Context, q postgres.Executor, _ tenant.Access) error {
				var raw []byte
				if e := q.QueryRowContext(ctx, `EXPLAIN (ANALYZE,BUFFERS,FORMAT JSON) `+trace.statement, trace.args...).Scan(&raw); e != nil {
					return errors.New("could not explain generated journal query")
				}
				return m18CheckPlan(raw, spec.index, float64(spec.count))
			}))
		})
	}
}

func TestM18AssertionExpiryPlan(t *testing.T) {
	e := r002Setup(t)
	other := e.create(t, "member", e.grants("query"))
	p := e.create(t, "member", e.grants("query"))
	scalarReviewTarget(t, e.f)
	_, err := e.f.operator.Exec(`INSERT INTO iam.service_assertions(tenant_id,principal_id,jti,expires_at)
	 SELECT $1,p,md5(i::text),now()+CASE WHEN i<=3 THEN interval '-1 day' ELSE interval '1 day' END
	 FROM generate_series(1,5000) i CROSS JOIN unnest(ARRAY[$2::uuid,$3::uuid]) p`, e.f.tenantA, p.id, other.id)
	scalarSQL(t, err)
	_, err = e.f.operator.Exec(`ANALYZE iam.service_assertions`)
	scalarSQL(t, err)
	var raw []byte
	// Explain the equivalent indexed selection. The actual DELETE is exercised
	// via the live, signed exchange below under the runtime role.
	err = e.f.operator.QueryRow(`EXPLAIN (ANALYZE,BUFFERS,FORMAT JSON)
	 SELECT jti FROM iam.service_assertions WHERE tenant_id=$1 AND principal_id=$2 AND expires_at<statement_timestamp()`, e.f.tenantA, p.id).Scan(&raw)
	if err != nil {
		t.Fatal("could not explain assertion expiry range")
	}
	scalarSQL(t, m18CheckPlan(raw, "service_assertions_expiry", 3))
	assertion := r002Assertion(t, p, e.f.tenantA, nil)
	r002Code(t, e.exchange(e.f.tenantA, assertion), 200, "")
	r002Code(t, e.exchange(e.f.tenantA, assertion), 401, "invalid_client")
	var expired, otherExpired int
	err = e.f.operator.QueryRow(`SELECT count(*) FILTER(WHERE principal_id=$2),count(*) FILTER(WHERE principal_id=$3) FROM iam.service_assertions WHERE tenant_id=$1 AND expires_at<now()`, e.f.tenantA, p.id, other.id).Scan(&expired, &otherExpired)
	if err != nil || expired != 0 || otherExpired != 3 {
		t.Fatal("expiry sweep did not preserve the other principal's evidence")
	}
}
