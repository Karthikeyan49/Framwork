package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/identity"
	"github.com/Karthikeyan49/Framwork/internal/platform/app"
	"github.com/Karthikeyan49/Framwork/internal/platform/traffic"
	"github.com/Karthikeyan49/Framwork/internal/runtime/data"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
)

func TestSyntheticFixtures(t *testing.T) {
	f := fixture{Seed: 18, Tenants: 50, Users: 5, Records: 1000001}
	if !f.valid() || f.rows(0) != 20001 || f.rows(49) != 20000 || !tenant.ValidID(f.parent(0)) || f.parent(0) == f.parent(1) {
		t.Fatal("fixture distribution or ID")
	}
	other := f
	other.Seed++
	if other.tenant(0) == f.tenant(0) || other.subject(0, 1) == f.subject(0, 1) {
		t.Fatal("seed did not select independent identities")
	}
	other = f
	other.Users = 1
	if other.valid() {
		t.Fatal("workflow requires two distinct users")
	}
	other = f
	other.Tenants = 1
	if other.valid() {
		t.Fatal("fixture would exceed the per-tenant aggregate input cap")
	}
	for _, large := range []bool{false, true} {
		id := dataApp
		if large {
			id = largeApp
			if n := len(application(id, true).Definitions); n != 2000 {
				t.Fatalf("large app has %d definitions", n)
			}
		}
		source, hash, err := fixtureSource(id, large)
		if err != nil || source.AppID() != id || len(hash) != 64 {
			t.Fatalf("generated app invalid: %v", err)
		}
		_, repeated, err := fixtureSource(id, large)
		if err != nil || repeated != hash {
			t.Fatal("reproducible fixture IR changed")
		}
	}
}

func TestFixtureTargetGuards(t *testing.T) {
	for _, tc := range []struct {
		uri   string
		allow bool
	}{
		{"postgres://framework_app@127.0.0.1/m18_load_unit?sslmode=disable", true},
		{"postgres://framework_app@127.0.0.1/framework?sslmode=disable", false},
		{"postgres://framework_app@127.0.0.1/m18_load_unit?sslmode=disable&dbname=elsewhere", false},
		{"postgres://framework_worker@127.0.0.1/m18_load_unit?sslmode=disable", false},
		{"postgres://framework_app@127.0.0.1,192.0.2.1/m18_load_unit?sslmode=disable", false},
		{"postgres://framework_app@127.0.0.1/m18_load_unit?sslmode=disable&options=-c%20role%3Dframework_migrator", false},
	} {
		if fixtureTarget(tc.uri, "m18_load_unit", "framework_app") != tc.allow {
			t.Fatal("effective PostgreSQL target guard mismatch")
		}
	}
	if fixtureTarget("postgres://framework_app@127.0.0.1/framework?sslmode=disable", "framework", "framework_app") {
		t.Fatal("fixture accepted ordinary development database")
	}
	for _, origin := range []string{"https://127.0.0.1:8080", "http://192.0.2.1:8080", "http://127.0.0.1:8080/v1", "http://localhost:8080", "http://127.0.0.1:8080?"} {
		if _, err := newClient(origin); err == nil {
			t.Fatal("client accepted non-literal-loopback origin or incompatible origin shape")
		}
	}
}

func TestIndexSetupUsesExactCheckpointAndGeneration(t *testing.T) {
	for _, unique := range []bool{false, true} {
		steps := 0
		h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var got map[string]int64
			if json.NewDecoder(r.Body).Decode(&got) != nil {
				t.Error("invalid request body")
			}
			want := map[string]int64{}
			path := "/register"
			if steps > 0 {
				path = "/build"
				want["expected_checkpoint"] = int64(steps - 1)
			}
			if unique {
				want["expected_generation"] = 0
				if steps > 0 {
					want["expected_generation"] = 2
				}
			}
			if r.URL.Path != path || !reflect.DeepEqual(got, want) {
				t.Error("unexpected checkpoint or generation request")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			states := []string{"BUILDING", "VERIFYING", "READY"}
			_ = json.NewEncoder(w).Encode(map[string]any{"state": states[steps], "checkpoint": steps, "generation": 2})
			steps++
		}))
		c, err := newClient(h.URL)
		if err != nil {
			h.Close()
			t.Fatal(err)
		}
		err = buildIndex(context.Background(), c, "", "sample", unique)
		h.Close()
		if err != nil || steps != 3 {
			t.Fatal("fixture did not reach READY via the expected checkpoints")
		}
	}
}

func TestScheduleCoversRosterAndWeights(t *testing.T) {
	f := fixture{Seed: 21, Tenants: 3, Users: 3}
	s, same := newSchedule(f.Seed), newSchedule(f.Seed)
	counts := make(map[string]int)
	seen := make(map[[2]int]bool)
	for i := range len(s.bag) * 10 {
		j := s.job(i, f.Tenants, f.Users)
		if same.job(i, f.Tenants, f.Users) != j {
			t.Fatal("seeded schedule diverged")
		}
		counts[j.class]++
		if j.class == "workflow_create" && j.tenant != 0 {
			t.Fatal("workflow escaped the configured worker tenant")
		}
		if j.class == "record_query" {
			seen[[2]int{j.tenant, j.user}] = true
		}
	}
	for _, c := range mix {
		if counts[c.class] != c.weight*10 {
			t.Fatal("weighted schedule drift")
		}
	}
	if len(seen) != f.Tenants*f.Users {
		t.Fatal("record traffic did not cover every tenant/user tuple")
	}
}

func TestScheduledServiceExchangesRespectNominalPeerAdmission(t *testing.T) {
	for _, rate := range []int{defaultRate, defaultRate * 3} {
		start := time.Unix(0, 0)
		now := start
		gate, err := traffic.New(traffic.DefaultLimits(), func() time.Time { return now })
		if err != nil {
			t.Fatal(err)
		}
		s := newSchedule(18)
		rejected := 0
		for i := range 300 * rate {
			job := s.job(i, 50, 5)
			if job.class == "service_exchange" {
				now = start.Add(time.Duration(i) * time.Second / time.Duration(rate))
				if !gate.Invalid(context.Background(), "127.0.0.1:12345").Allowed() {
					rejected++
				}
			}
		}
		if (rejected == 0) != (rate == defaultRate) {
			t.Fatalf("unexpected peer admission at %d scenarios/s: %d refusals", rate, rejected)
		}
	}
}

func TestFixtureRowWitnessRefusesIncorrectDimensions(t *testing.T) {
	id := fixture{Seed: 18}.tenant(0)
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q data.Query
		if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&q) != nil || q.Aggregate == nil ||
			q.Aggregate.Op != "count" || q.Aggregate.Execution != data.SQLAggregateV1 {
			t.Error("preflight did not request an exact SQL count")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		count := 16
		if r.URL.Path == previewPath(tenantPath(id))+"/entities/entity.vendor/query" {
			count = 4
		} else if r.URL.Path != contactPath(tenantPath(id))+"/query" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(data.Page{Aggregate: &data.AggregateResult{Count: count}})
	}))
	defer h.Close()
	c, err := newClient(h.URL)
	if err != nil {
		t.Fatal(err)
	}
	subject := loadTenant{id: id, tokens: []string{"sample"}}
	if checkFixtureRows(context.Background(), c, subject, 20) != nil || checkFixtureRows(context.Background(), c, subject, 200) == nil {
		t.Fatal("fixture evidence accepted a mislabelled count or refused the matching fixture")
	}
}

func TestRouteFlowAndRedaction(t *testing.T) {
	const marker = "synthetic-sensitive-response-marker"
	var seen []string
	f := fixture{Seed: 18, Tenants: 1, Users: 2}
	id := f.tenant(0)
	root := tenantPath(id)
	inst := f.parent(0)
	flow := previewPath(root) + "/workflows/" + reviewWorkflow + "/instances/" + inst
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.Path)
		w.Header().Set(app.LoadDatabaseTimeHeader, "1500")
		switch r.URL.Path {
		case contactPath(root) + "/commands":
			var body struct {
				Operation string `json:"operation"`
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Operation != "create_and_start" || r.Header.Get("Authorization") != "Bearer actor" {
				t.Error("incorrect workflow command")
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"workflow_instance_id": inst})
		case flow:
			_ = json.NewEncoder(w).Encode(map[string]any{"id": inst, "status": "WAITING_APPROVAL", "version": 5, "state_id": "state.approval"})
		case flow + "/signals":
			if r.Header.Get("Authorization") != "Bearer approver" {
				t.Error("approval must use its own actor")
			}
			w.WriteHeader(409)
			_, _ = w.Write([]byte(marker))
		case "/redirect":
			http.Redirect(w, r, contactPath(root)+"/commands", 307)
		default:
			w.WriteHeader(404)
		}
	}))
	defer h.Close()
	c, err := newClient(h.URL)
	if err != nil {
		t.Fatal(err)
	}
	w := workload{c: c, tenants: []loadTenant{{id: id, tokens: []string{"actor", "approver"}}}}
	var results []sample
	w.execute(context.Background(), job{class: "workflow_create"}, func(s sample) { results = append(results, s) })
	if len(results) != 3 || results[0].failure != "" || results[1].class != "workflow_status" || results[2].failure != "http_409" || results[2].database != 1500 || strings.Contains(results[2].err().Error(), marker) {
		t.Fatal("workflow request sequence, safe error class or DB timing failed")
	}
	s := c.call(context.Background(), "record_command", http.MethodPost, "/redirect", "actor", struct{}{}, nil)
	if s.failure != "http_307" || len(seen) != 4 {
		t.Fatal("redirect was followed or not counted")
	}
}

func TestGateAndReports(t *testing.T) {
	b, digest, err := readBudgets("../../tests/performance/m18-budgets.json")
	if err != nil || b.Status != "proposal" || len(digest) != 64 {
		t.Fatal("checked-in budget missing or invalid")
	}
	p := phase{stats: map[string]*classStats{}, offered: 100, started: 100, seconds: 2}
	for _, name := range routeClasses() {
		stats := &classStats{Errors: make(map[string]int)}
		for i := 1; i <= 100; i++ {
			stats.add(sample{class: name, attempted: true, hasDBTime: true, latency: time.Duration(i) * time.Millisecond, database: time.Millisecond})
		}
		p.stats[name] = stats
	}
	before := app.LoadPool{Instance: "sample-instance", WaitCount: 4, WaitNS: 1000000}
	after := app.LoadPool{Instance: before.Instance, WaitCount: 7, WaitNS: 3500000}
	r := makeReport(fixture{}, runOptions{}, phase{}, p, b, digest, before, after)
	s := r.Classes["record_query"]
	if s.P50MS != 50 || s.P95MS != 95 || s.P99MS != 99 || s.Throughput != 50 || *r.PoolWaitCount != 3 || *r.PoolWaitMS != 2.5 || len(r.Violations) != 0 {
		t.Fatal("percentiles, rate, pool deltas or the valid budget baseline")
	}
	dir := filepath.Join(t.TempDir(), "new-report")
	if r.write(dir) != nil || r.write(dir) == nil {
		t.Fatal("report write failed or overwrote existing evidence")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "report.json"))
	var decoded report
	if err != nil || json.Unmarshal(raw, &decoded) != nil || decoded.Classes["record_query"].P99MS != 99 {
		t.Fatal("JSON report cannot be consumed")
	}
	if md := r.markdown(); !strings.Contains(md, "| record_query | 100 | 50.00 | 50.000 | 95.000 | 99.000 |") || !strings.Contains(md, "3, 2.500 ms") || strings.Contains(md, before.Instance) {
		t.Fatal("Markdown summary or redaction invalid")
	}
	s.P95MS, s.MaxDBMS, s.ErrorRate, s.MissingSuccessDB = 251, 751, 0.02, 1
	delete(r.Classes, "journal_post")
	r.DropRate, r.PoolWaitCount = .02, nil
	violations := evaluate(r, b)
	for _, want := range []string{"measurement window incomplete", "database pool telemetry missing or reset", "offered scenario drop rate exceeded", "record_query: database timing incomplete", "record_query: p95 latency exceeded", "record_query: error rate exceeded", "record_query: maximum database time exceeded", "journal_post: insufficient successful samples"} {
		if want == "measurement window incomplete" {
			r.Interrupted = true
			violations = evaluate(r, b)
		}
		if !slices.Contains(violations, want) {
			t.Fatalf("missing violation %s", want)
		}
	}
	if percentile(nil, 95) != 0 || percentile([]time.Duration{3}, 99) != 3 {
		t.Fatal("empty or singleton percentile")
	}
}

func TestDevTokenUsesLocalIdentityProfile(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal("could not generate synthetic signing key")
	}
	jwks, err := json.Marshal(map[string]any{"keys": []map[string]string{{
		"kty": "RSA", "kid": "local-v1", "alg": "RS256", "use": "sig",
		"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
	}}})
	if err != nil {
		t.Fatal("could not encode synthetic public key")
	}
	token, err := devToken(key, "synthetic-load-user")
	if err != nil {
		t.Fatal(err)
	}
	for _, wantAudience := range []string{audience, identity.ServiceAudience("sample")} {
		verifier, err := identity.NewVerifier(issuer, wantAudience, jwks)
		if err != nil {
			t.Fatal("could not build verifier")
		}
		if _, err := verifier.Verify(token); (err == nil) != (wantAudience == audience) {
			t.Fatal("development token did not enforce its audience")
		}
	}
}

func TestClientSkipsStayOutOfRouteErrorRate(t *testing.T) {
	c := &classStats{Errors: make(map[string]int), ClientSkips: make(map[string]int)}
	for range 98 {
		c.add(sample{class: "member_count", attempted: true, latency: time.Millisecond, hasDBTime: true, database: time.Millisecond})
	}
	c.add(sample{class: "member_count", failure: "client_saturated"})
	c.add(sample{class: "member_count", failure: "generator_late"})
	c.summarize(1)
	if c.ErrorRate != 0 || c.Successes != 98 || c.Attempts != 98 || c.ClientSkips["client_saturated"] != 1 || c.ClientSkips["generator_late"] != 1 || len(c.Errors) != 0 {
		t.Fatal("generator skips were counted as route errors or lost")
	}
	c.add(sample{class: "member_count", attempted: true, latency: time.Millisecond, failure: "http_500"})
	c.summarize(1)
	if c.ErrorRate != 1.0/99 || c.Errors["http_500"] != 1 {
		t.Fatal("an attempted failure must still count as a route error")
	}
	r := report{Classes: map[string]*classStats{}}
	for _, class := range routeClasses() {
		r.Classes[class] = &classStats{Errors: map[string]int{}}
	}
	r.Classes["member_count"] = c
	if md := r.markdown(); !strings.Contains(md, "http_500=1, skipped client_saturated=1, generator_late=1") {
		t.Fatal("Markdown must show generator skips apart from errors")
	}
}
