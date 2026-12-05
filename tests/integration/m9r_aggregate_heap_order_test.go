//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"sync/atomic"
	"testing"

	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/policy"
	"github.com/Karthikeyan49/Framwork/internal/runtime/data"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// ADR080: filtered SQL_V1 aggregates on mapped datasets disable plain index
// scans only inside their own statement window and restore the caller's
// setting afterwards. Unmapped namespaces never change the setting.
func aggregateFilteredQuery() data.Query {
	q := aggregateQuery("sum", aggregateBalance)
	q.Filter = &data.Filter{Op: "eq", Field: aggregateUnits, Value: json.RawMessage(`9007199254740991`)}
	return q
}

// aggregateAdopt maps the aggregate fixture's version 2 namespace to an open
// dataset generation.
func aggregateAdopt(t *testing.T, f *iamFixture, h http.Handler, token, app string) {
	t.Helper()
	root := "/v1/tenants/" + f.tenantA + "/preview/" + app
	witness := m9rDatasetWitness(t, h, root+"/versions/2", token)
	d := m9rDatasetCreate(t, h, root+"/datasets", token, "ADOPT", witness)
	path := root + "/datasets/" + d.ID
	for n := 0; d.State != "OPEN" && n < 50; n++ {
		w := m5Call(h, path+"/verify", token, struct{}{})
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &d) != nil {
			t.Fatal("aggregate adoption", w.Code)
		}
	}
	if d.State != "OPEN" {
		t.Fatal("aggregate adoption sealed")
	}
}

type aggregateIndexScanCount struct{ off atomic.Int64 }

func (c *aggregateIndexScanCount) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if d.SQL == `SELECT set_config('enable_indexscan','off',true)` {
		c.off.Add(1)
	}
	return ctx
}
func (*aggregateIndexScanCount) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestM9RSQLAggregateIndexScanOnlyForMappedFilters(t *testing.T) {
	m8Database(t)
	f, h, base, token, app := aggregateFixture(t)
	want := aggregateSeed(t, f, h, base, token, app, 6)
	p, err := f.verifier.Verify(token)
	scalarSQL(t, err)
	guard := data.Guard(func(context.Context, string, data.Resource) error { return nil })
	resolve := data.ScopeResolver(func(context.Context, string, data.Resource) (policy.DataScope, error) {
		return policy.DataScope{Kind: "ALL"}, nil
	})
	count := &aggregateIndexScanCount{}
	cfg, err := pgx.ParseConfig(os.Getenv("DATABASE_URL"))
	scalarSQL(t, err)
	cfg.Tracer = count
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	run := func(query data.Query) {
		t.Helper()
		s := scalarScope(t, h, base, token)
		err := postgres.WithRuntime(context.Background(), db, func(ctx context.Context, q postgres.Executor) error {
			a, err := m3Scope(f, ctx, q, p, f.tenantA)
			if err != nil {
				return err
			}
			page, err := (data.Store{}).QueryVisibleWithPolicy(ctx, q, s, a, "entity.contact", query, policy.Native{}, guard, resolve)
			if err != nil {
				return err
			}
			if page.Aggregate == nil || page.Aggregate.Sum != want[aggregateBalance] || page.Aggregate.Count != 6 {
				t.Fatal("index-scan scope changed the aggregate result")
			}
			return nil
		})
		scalarSQL(t, err)
	}
	run(aggregateFilteredQuery())
	run(aggregateQuery("sum", aggregateBalance))
	if count.off.Load() != 0 {
		t.Fatal("unmapped aggregate changed enable_indexscan")
	}
	aggregateAdopt(t, f, h, token, app)
	run(aggregateQuery("sum", aggregateBalance))
	if count.off.Load() != 0 {
		t.Fatal("unfiltered mapped aggregate changed enable_indexscan")
	}
	run(aggregateFilteredQuery())
	if count.off.Load() != 1 {
		t.Fatal("filtered mapped aggregate kept plain index scans")
	}
}

func TestM9RSQLAggregateFilteredHeapOrderRestoresIndexScan(t *testing.T) {
	m8Database(t)
	f, h, base, token, app := aggregateFixture(t)
	want := aggregateSeed(t, f, h, base, token, app, 6)
	aggregateAdopt(t, f, h, token, app)
	s := scalarScope(t, h, base, token)
	p, err := f.verifier.Verify(token)
	scalarSQL(t, err)
	guard := data.Guard(func(context.Context, string, data.Resource) error { return nil })
	resolve := data.ScopeResolver(func(context.Context, string, data.Resource) (policy.DataScope, error) {
		return policy.DataScope{Kind: "ALL"}, nil
	})
	for _, initial := range []string{"on", "off"} {
		for _, filtered := range []bool{true, false} {
			err = postgres.WithRuntime(context.Background(), f.db, func(ctx context.Context, q postgres.Executor) error {
				a, err := m3Scope(f, ctx, q, p, f.tenantA)
				if err != nil {
					return err
				}
				if _, err := q.ExecContext(ctx, `SELECT set_config('enable_indexscan',$1,true)`, initial); err != nil {
					return err
				}
				query := aggregateQuery("sum", aggregateBalance)
				if filtered {
					query = aggregateFilteredQuery()
				}
				for range 2 {
					page, err := (data.Store{}).QueryVisibleWithPolicy(ctx, q, s, a, "entity.contact", query, policy.Native{}, guard, resolve)
					if err != nil {
						return err
					}
					if page.Aggregate == nil || page.Aggregate.Sum != want[aggregateBalance] || page.Aggregate.Count != 6 {
						t.Fatal("filtered heap-order aggregate changed result", filtered)
					}
					var after string
					if err := q.QueryRowContext(ctx, `SELECT current_setting('enable_indexscan')`).Scan(&after); err != nil {
						return err
					}
					if after != initial {
						t.Fatal("aggregate leaked enable_indexscan into the caller transaction", initial, filtered)
					}
				}
				return nil
			})
			scalarSQL(t, err)
		}
	}
}

type aggregateIndexScanFault struct {
	fired atomic.Bool
	armed atomic.Bool
}

func (f *aggregateIndexScanFault) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if d.SQL == `SELECT set_config('enable_indexscan',$1,true)` && f.armed.Load() && f.fired.CompareAndSwap(false, true) {
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		return cancelled
	}
	return ctx
}
func (*aggregateIndexScanFault) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func TestM9RSQLAggregateIndexScanRestoreFailureSuppressesResult(t *testing.T) {
	m8Database(t)
	f, h, base, token, app := aggregateFixture(t)
	aggregateSeed(t, f, h, base, token, app, 2)
	aggregateAdopt(t, f, h, token, app)
	s := scalarScope(t, h, base, token)
	p, err := f.verifier.Verify(token)
	scalarSQL(t, err)
	guard := data.Guard(func(context.Context, string, data.Resource) error { return nil })
	resolve := data.ScopeResolver(func(context.Context, string, data.Resource) (policy.DataScope, error) {
		return policy.DataScope{Kind: "ALL"}, nil
	})
	fault := &aggregateIndexScanFault{}
	cfg, err := pgx.ParseConfig(os.Getenv("DATABASE_URL"))
	scalarSQL(t, err)
	cfg.Tracer = fault
	db := stdlib.OpenDB(*cfg)
	defer db.Close()
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	var expectedDB, actualDB, role, initial string
	scalarSQL(t, f.db.QueryRow(`SELECT current_database()`).Scan(&expectedDB))
	scalarSQL(t, db.QueryRow(`SELECT current_database(),session_user,current_setting('enable_indexscan')`).Scan(&actualDB, &role, &initial))
	if actualDB != expectedDB || role != "framework_app" {
		t.Fatal("index-scan fault target mismatch")
	}
	var page data.Page
	err = postgres.WithRuntime(context.Background(), db, func(ctx context.Context, q postgres.Executor) error {
		a, err := m3Scope(f, ctx, q, p, f.tenantA)
		if err != nil {
			return err
		}
		fault.armed.Store(true)
		page, err = (data.Store{}).QueryVisibleWithPolicy(ctx, q, s, a, "entity.contact", aggregateFilteredQuery(), policy.Native{}, guard, resolve)
		return err
	})
	if err == nil || !fault.fired.Load() || page.Aggregate != nil || len(page.Records) != 0 {
		t.Fatal("index-scan restoration failure exposed a result")
	}
	var after string
	scalarSQL(t, db.QueryRow(`SELECT current_setting('enable_indexscan')`).Scan(&after))
	if after != initial {
		t.Fatal("enable_indexscan leaked through reused pool")
	}
}
