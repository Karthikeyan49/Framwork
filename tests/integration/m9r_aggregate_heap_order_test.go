//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"os"
	"sync/atomic"
	"testing"

	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/policy"
	"github.com/Karthikeyan49/Framwork/internal/runtime/data"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// ADR080: filtered SQL_V1 aggregates disable plain index scans only inside
// their own statement window and restore the caller's setting afterwards.
func aggregateFilteredQuery() data.Query {
	q := aggregateQuery("sum", aggregateBalance)
	q.Filter = &data.Filter{Op: "eq", Field: aggregateUnits, Value: json.RawMessage(`9007199254740991`)}
	return q
}

func TestM9RSQLAggregateFilteredHeapOrderRestoresIndexScan(t *testing.T) {
	m8Database(t)
	f, h, base, token, app := aggregateFixture(t)
	want := aggregateSeed(t, f, h, base, token, app, 6)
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
