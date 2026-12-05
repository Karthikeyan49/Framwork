package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/platform/app"
)

type limit struct {
	P95MS        float64 `json:"p95_ms"`
	MaxErrorRate float64 `json:"max_error_rate"`
	MaxDBMS      float64 `json:"max_db_ms"`
	MinSuccesses int     `json:"min_successes"`
}

type budgets struct {
	Status      string           `json:"status"`
	MaxDropRate float64          `json:"max_drop_rate"`
	Classes     map[string]limit `json:"classes"`
}

func routeClasses() []string {
	classes := make([]string, 0, len(mix)+len(followupClasses))
	for _, c := range mix {
		classes = append(classes, c.class)
	}
	return append(classes, followupClasses...)
}

func readBudgets(path string) (budgets, string, error) {
	file, err := os.Open(path)
	if err != nil {
		return budgets{}, "", errors.New("budget file unavailable")
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, 32769))
	if err != nil || len(raw) > 32768 {
		return budgets{}, "", errors.New("budget file unavailable or too large")
	}
	var b budgets
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	var trailing any
	if d.Decode(&b) != nil || d.Decode(&trailing) != io.EOF ||
		(b.Status != "proposal" && b.Status != "reviewed") || b.MaxDropRate < 0 || b.MaxDropRate >= 1 || len(b.Classes) != len(routeClasses()) {
		return budgets{}, "", errors.New("invalid budget file")
	}
	for _, name := range routeClasses() {
		l, ok := b.Classes[name]
		if !ok || l.P95MS <= 0 || l.MaxDBMS <= 0 || l.MinSuccesses < 1 || l.MaxErrorRate < 0 || l.MaxErrorRate >= 1 {
			return budgets{}, "", fmt.Errorf("budget missing or invalid for %s", name)
		}
	}
	return b, fmt.Sprintf("%x", sha256.Sum256(raw)), nil
}

type classStats struct {
	latencies        []time.Duration
	negative, absent int
	DBSamples        int            `json:"db_samples"`
	Attempts         int            `json:"http_attempts"`
	Successes        int            `json:"successes"`
	Errors           map[string]int `json:"errors"`
	ClientSkips      map[string]int `json:"client_skips"`
	P50MS            float64        `json:"p50_ms"`
	P95MS            float64        `json:"p95_ms"`
	P99MS            float64        `json:"p99_ms"`
	MaxDBMS          float64        `json:"max_db_ms"`
	MissingSuccessDB int            `json:"successes_without_db_time"`
	Throughput       float64        `json:"successful_requests_per_second"`
	ErrorRate        float64        `json:"error_rate"`
}

func milliseconds(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

// clientSkip reports scenarios the generator never started. The offered scenario
// drop rate already counts them, so they are kept out of route error rates.
func clientSkip(failure string) bool {
	return failure == "generator_late" || failure == "client_saturated"
}

func (c *classStats) add(s sample) {
	if clientSkip(s.failure) {
		if c.ClientSkips == nil {
			c.ClientSkips = make(map[string]int)
		}
		c.ClientSkips[s.failure]++
		return
	}
	if s.attempted {
		c.Attempts++
		c.latencies = append(c.latencies, s.latency)
	} else {
		c.absent++
	}
	if s.hasDBTime {
		c.DBSamples++
		c.MaxDBMS = max(c.MaxDBMS, milliseconds(s.database))
	}
	if s.failure == "" {
		c.Successes++
		if !s.hasDBTime || s.database == 0 {
			c.MissingSuccessDB++
		}
		return
	}
	c.negative++
	c.Errors[s.failure]++
}

func percentile(sorted []time.Duration, p int) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	return sorted[(p*len(sorted)+99)/100-1]
}

func (c *classStats) summarize(elapsed float64) {
	slices.Sort(c.latencies)
	c.P50MS = milliseconds(percentile(c.latencies, 50))
	c.P95MS = milliseconds(percentile(c.latencies, 95))
	c.P99MS = milliseconds(percentile(c.latencies, 99))
	c.latencies = nil
	if elapsed > 0 {
		c.Throughput = float64(c.Successes) / elapsed
	}
	if n := c.Attempts + c.absent; n > 0 {
		c.ErrorRate = float64(c.negative) / float64(n)
	}
}

type report struct {
	Version        int                    `json:"version"`
	Fixture        fixture                `json:"fixture"`
	Options        runOptions             `json:"options"`
	BudgetStatus   string                 `json:"budget_status"`
	BudgetSHA256   string                 `json:"budget_sha256"`
	ElapsedSeconds float64                `json:"elapsed_seconds_with_drain"`
	Offered        int                    `json:"offered_scenarios"`
	Started        int                    `json:"started_scenarios"`
	DropRate       float64                `json:"dropped_scenario_rate"`
	HTTPAttempts   int                    `json:"http_attempts"`
	Successes      int                    `json:"http_successes"`
	Throughput     float64                `json:"successful_requests_per_second"`
	PoolWaitCount  *int64                 `json:"db_pool_wait_count"`
	PoolWaitMS     *float64               `json:"db_pool_wait_ms"`
	Interrupted    bool                   `json:"interrupted"`
	WarmupErrors   int                    `json:"warmup_errors"`
	Classes        map[string]*classStats `json:"classes"`
	Violations     []string               `json:"violations"`
}

func makeReport(f fixture, o runOptions, warm, measured phase, b budgets, digest string, before, after app.LoadPool) report {
	r := report{Version: 1, Fixture: f, Options: o, BudgetStatus: b.Status, BudgetSHA256: digest, ElapsedSeconds: measured.seconds,
		Offered: measured.offered, Started: measured.started, Interrupted: measured.interrupted || warm.interrupted, Classes: measured.stats, Violations: []string{}}
	if r.Offered > 0 {
		r.DropRate = float64(r.Offered-r.Started) / float64(r.Offered)
	}
	if before.Instance != "" && before.Instance == after.Instance && after.WaitCount >= before.WaitCount && after.WaitNS >= before.WaitNS {
		count, ms := after.WaitCount-before.WaitCount, milliseconds(time.Duration(after.WaitNS-before.WaitNS))
		r.PoolWaitCount, r.PoolWaitMS = &count, &ms
	}
	for _, stats := range warm.stats {
		r.WarmupErrors += stats.negative
	}
	for _, stats := range r.Classes {
		stats.summarize(r.ElapsedSeconds)
		r.HTTPAttempts += stats.Attempts
		r.Successes += stats.Successes
		r.Throughput += stats.Throughput
	}
	r.Violations = evaluate(r, b)
	return r
}

func evaluate(r report, b budgets) []string {
	v := []string{}
	if r.Interrupted || r.Offered == 0 {
		v = append(v, "measurement window incomplete")
	}
	if r.PoolWaitCount == nil || r.PoolWaitMS == nil {
		v = append(v, "database pool telemetry missing or reset")
	}
	if r.DropRate > b.MaxDropRate {
		v = append(v, "offered scenario drop rate exceeded")
	}
	for _, class := range routeClasses() {
		s, l := r.Classes[class], b.Classes[class]
		if s == nil || s.Successes < l.MinSuccesses {
			v = append(v, class+": insufficient successful samples")
		}
		if s == nil || s.DBSamples == 0 || s.MissingSuccessDB != 0 {
			v = append(v, class+": database timing incomplete")
		}
		if s == nil {
			continue
		}
		if s.P95MS > l.P95MS {
			v = append(v, class+": p95 latency exceeded")
		}
		if s.ErrorRate > l.MaxErrorRate {
			v = append(v, class+": error rate exceeded")
		}
		if s.MaxDBMS > l.MaxDBMS {
			v = append(v, class+": maximum database time exceeded")
		}
	}
	return v
}

func (r report) markdown() string {
	var out strings.Builder
	fmt.Fprintf(&out, "# M18 mixed load\n\nBudget status **%s**. Seed %d, %d tenants, %d users per tenant, %d seeded records.\n\n", r.BudgetStatus, r.Fixture.Seed, r.Fixture.Tenants, r.Fixture.Users, r.Fixture.Records)
	fmt.Fprintf(&out, "Offered %d scenarios at %d/s with concurrency %d. Started %d and dropped %.2f%%. Completed %d successful HTTP requests in %.2f s including drain (%.2f/s). Warm-up errors %d.\n\n", r.Offered, r.Options.Rate, r.Options.Concurrency, r.Started, 100*r.DropRate, r.Successes, r.ElapsedSeconds, r.Throughput, r.WarmupErrors)
	if r.PoolWaitCount == nil || r.PoolWaitMS == nil {
		out.WriteString("DB pool waits unavailable.\n\n")
	} else {
		fmt.Fprintf(&out, "DB pool waits %d, %.3f ms cumulative.\n\n", *r.PoolWaitCount, *r.PoolWaitMS)
	}
	out.WriteString("| Route class | Attempts | Success/s | p50 ms | p95 ms | p99 ms | Max DB ms | Errors |\n|---|---:|---:|---:|---:|---:|---:|---|\n")
	for _, class := range routeClasses() {
		s := r.Classes[class]
		kinds := make([]string, 0, len(s.Errors))
		for k, n := range s.Errors {
			kinds = append(kinds, fmt.Sprintf("%s=%d", k, n))
		}
		slices.Sort(kinds)
		skips := make([]string, 0, len(s.ClientSkips))
		for k, n := range s.ClientSkips {
			skips = append(skips, fmt.Sprintf("%s=%d", k, n))
		}
		slices.Sort(skips)
		if len(skips) > 0 {
			kinds = append(kinds, "skipped "+strings.Join(skips, ", "))
		}
		p50, p95, p99, db := "—", "—", "—", "—"
		if s.Attempts > 0 {
			p50, p95, p99 = fmt.Sprintf("%.3f", s.P50MS), fmt.Sprintf("%.3f", s.P95MS), fmt.Sprintf("%.3f", s.P99MS)
		}
		if s.DBSamples > 0 {
			db = fmt.Sprintf("%.3f", s.MaxDBMS)
		}
		fmt.Fprintf(&out, "| %s | %d | %.2f | %s | %s | %s | %s | %.2f%% %s |\n", class, s.Attempts, s.Throughput, p50, p95, p99, db, 100*s.ErrorRate, strings.Join(kinds, ", "))
	}
	if len(r.Violations) == 0 {
		out.WriteString("\nBudget thresholds met.\n")
	} else {
		out.WriteString("\nBudget violations\n\n")
		for _, v := range r.Violations {
			fmt.Fprintf(&out, "- %s\n", v)
		}
	}
	return out.String()
}

func (r report) write(dir string) error {
	raw, err := json.MarshalIndent(r, "", "  ")
	if err != nil || os.Mkdir(dir, 0o700) != nil {
		return errors.New("report output must be a new directory under an existing parent")
	}
	if os.WriteFile(filepath.Join(dir, "report.json"), append(raw, '\n'), 0o600) != nil ||
		os.WriteFile(filepath.Join(dir, "report.md"), []byte(r.markdown()), 0o600) != nil {
		return errors.New("report write failed; inspect the output directory for partial evidence")
	}
	return nil
}
