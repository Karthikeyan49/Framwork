package observability

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

func TestRegionalTelemetryExport(t *testing.T) {
	for _, tc := range []struct {
		name    string
		regions Residency
		want    int64
	}{
		{"unset", Residency{}, 1},
		{"local", Residency{"eu-west-1", "eu-west-1"}, 1},
		{"unknown collector", Residency{"eu-west-1", ""}, 0},
		{"remote collector", Residency{"eu-west-1", "us-east-1"}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var traces, metrics atomic.Int64
			collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/traces":
					traces.Add(1)
				case "/v1/metrics":
					metrics.Add(1)
				}
				w.WriteHeader(http.StatusOK)
			}))
			defer collector.Close()
			ctx := trace.ContextWithSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{
				TraceID: trace.TraceID{1}, SpanID: trace.SpanID{1}, TraceFlags: trace.FlagsSampled,
			}))
			p, err := StartRegional(ctx, "test", "test", collector.URL, tc.regions, slog.New(slog.NewTextHandler(io.Discard, nil)))
			if err != nil {
				t.Fatal(err)
			}
			defer p.Shutdown(ctx)
			ctx, span := p.Traces.Tracer("test").Start(ctx, "tenant work")
			span.SetAttributes(attribute.String("tenant_id", "fixture-only"))
			span.End()
			counter, err := p.Metrics.Meter("test").Int64Counter("fixture.counter")
			if err != nil {
				t.Fatal(err)
			}
			counter.Add(ctx, 1, metric.WithAttributes(attribute.String("tenant_id", "fixture-only")))
			if err := p.Traces.ForceFlush(ctx); err != nil {
				t.Fatal(err)
			}
			if err := p.Metrics.ForceFlush(ctx); err != nil {
				t.Fatal(err)
			}
			if traces.Load() != tc.want || metrics.Load() != tc.want {
				t.Fatalf("trace batches=%d metric batches=%d, want %d each", traces.Load(), metrics.Load(), tc.want)
			}
		})
	}
}
