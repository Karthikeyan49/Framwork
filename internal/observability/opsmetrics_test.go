package observability

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestCountersUseClosedAttributes(t *testing.T) {
	reader := metric.NewManualReader()
	otel.SetMeterProvider(metric.NewMeterProvider(metric.WithReader(reader)))
	ctx := context.Background()
	EntitlementDenied(ctx, SurfaceAPI)
	EntitlementDenied(ctx, SurfaceWorkflow)
	EntitlementDenied(ctx, "11111111-2222-4333-8444-555555555555") // never a tenant id
	ServiceTokenExchange(ctx, OutcomeIssued)
	ServiceTokenExchange(ctx, "secret-token-value")
	DocumentRefused(ctx, ReasonIncomplete)
	WorkflowOutcomeFailed(ctx, CauseConflict)
	AIResidencyRefused(ctx)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatal(err)
	}
	counts := map[string]map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("%s is not a counter", m.Name)
			}
			counts[m.Name] = map[string]int64{}
			for _, dp := range sum.DataPoints {
				key := ""
				for _, kv := range dp.Attributes.ToSlice() {
					key += string(kv.Key) + "=" + kv.Value.Emit()
				}
				counts[m.Name][key] = dp.Value
			}
		}
	}
	want := map[string]map[string]int64{
		EntitlementDeniedMetric:  {"surface=api": 1, "surface=workflow": 1, "surface=other": 1},
		ServiceTokenMetric:       {"outcome=issued": 1, "outcome=other": 1},
		DocumentRefusedMetric:    {"reason=incomplete": 1},
		WorkflowOutcomeMetric:    {"cause=conflict": 1},
		AIResidencyRefusedMetric: {"": 1},
	}
	for name, points := range want {
		for key, value := range points {
			if counts[name][key] != value {
				t.Fatalf("%s{%s} = %d, want %d (all: %v)", name, key, counts[name][key], value, counts)
			}
		}
		if len(counts[name]) != len(points) {
			t.Fatalf("%s has unexpected series %v", name, counts[name])
		}
	}
}
