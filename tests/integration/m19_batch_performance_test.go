//go:build integration && performance

package integration

import (
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/Karthikeyan49/Framwork/fwclient"
	"github.com/Karthikeyan49/Framwork/internal/audit"
)

func TestM19BatchTenThousandSteps(t *testing.T) {
	if os.Getenv("M19_BATCH_PERFORMANCE") != "true" {
		t.Skip("set M19_BATCH_PERFORMANCE=true on the PostgreSQL reference profile")
	}
	requireM9RReferencePostgres(t)
	f := m19Setup(t, audit.Postgres{}, false)
	in := f.request(t)
	for i := 0; i < 10000; i++ {
		in.Steps = append(in.Steps, m19Record("Capacity fixture"))
	}
	runtime.GC()
	var baseline runtime.MemStats
	runtime.ReadMemStats(&baseline)
	finished, measured := make(chan struct{}), make(chan uint64, 1)
	go func() {
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		peak := baseline.HeapAlloc
		for {
			select {
			case <-ticker.C:
				var stats runtime.MemStats
				runtime.ReadMemStats(&stats)
				peak = max(peak, stats.HeapAlloc)
			case <-finished:
				measured <- peak - baseline.HeapAlloc
				return
			}
		}
	}()
	start := time.Now()
	w := m5Call(f.handler, f.root+"/batches", f.token, in)
	elapsed := time.Since(start)
	close(finished)
	heap := <-measured
	var r fwclient.BatchReceipt
	m16bJSON(t, w, &r)
	t.Logf("10,000 creates: elapsed=%s sampled extra Go heap=%d bytes", elapsed, heap)
	if r.StepCount != 10000 || len(r.CreatedRecordIDs) != 10000 || elapsed > 150*time.Second || heap > 128<<20 {
		t.Fatal("10,000-step gate exceeds 150 seconds or 128 MiB additional sampled Go heap")
	}
}
