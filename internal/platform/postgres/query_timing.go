package postgres

import (
	"context"
	"database/sql"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
)

type queryTimingKey struct{}
type queryStartKey struct{}

// QueryTiming belongs to one synchronous API request. It stores durations only.
type QueryTiming struct{ elapsed atomic.Int64 }

func WithQueryTiming(ctx context.Context) (context.Context, *QueryTiming) {
	timing := &QueryTiming{}
	return context.WithValue(ctx, queryTimingKey{}, timing), timing
}

func (t *QueryTiming) Elapsed() time.Duration { return time.Duration(t.elapsed.Load()) }

func queryTimingFrom(ctx context.Context) *QueryTiming {
	timing, _ := ctx.Value(queryTimingKey{}).(*QueryTiming)
	return timing
}

type queryTracer struct{}

func (queryTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	if queryTimingFrom(ctx) == nil {
		return ctx
	}
	return context.WithValue(ctx, queryStartKey{}, time.Now())
}

func (queryTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryEndData) {
	if start, ok := ctx.Value(queryStartKey{}).(time.Time); ok {
		queryTimingFrom(ctx).elapsed.Add(time.Since(start).Nanoseconds())
	}
}

// OpenForLoad uses the same pool configuration as Open and opts into driver
// timing. The ordinary API, workers, and operator tools never enable this tracer.
func OpenForLoad(raw string) (*sql.DB, error) { return open(raw, queryTracer{}) }
