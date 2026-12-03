package dr

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

const sampleFingerprint = `{"format":"framework-dr-fingerprint-v1","database":"m8_delivery_x","taken_at":"2026-12-03T10:00:00.000000Z",
"migrations":{"max_version":99,"applied":79},
"tables":[{"table":"audit.entries","tenant_scoped":true,"rows":{"aaaaaaaa-0000-4000-8000-000000000001":42}},{"table":"iam.users","tenant_scoped":false,"rows":{"all":3}}],
"audit":{"total":42,"by_tenant":{"aaaaaaaa-0000-4000-8000-000000000001":{"count":42,"digest":"` + "1111111111111111111111111111111111111111111111111111111111111111" + `"}},
 "retention":{"aaaaaaaa-0000-4000-8000-000000000001":{"runs":2,"head":"` + "2222222222222222222222222222222222222222222222222222222222222222" + `","chain_ok":true}}},
"active_releases":[{"tenant_id":"aaaaaaaa-0000-4000-8000-000000000001","app_id":"app.orders","artifact_hash":"` + "3333333333333333333333333333333333333333333333333333333333333333" + `","generation":1,"body_sha256":"` + "3333333333333333333333333333333333333333333333333333333333333333" + `","body_bytes":1200}],
"stored_artifacts":[{"table":"control.release_bundles","count":1,"hash_mismatches":0,"digest":"x"}],
"release_history":[],
"outbox":{"intents":0,"envelopes":0,"deliveries":{},"inbox":0,"workflow_outbox":0,"command_receipts":4},
"residency":{"eu-west-1":1}}`

func fingerprint(t *testing.T, edit func(map[string]any)) Fingerprint {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(sampleFingerprint), &doc); err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		edit(doc)
	}
	raw, _ := json.Marshal(doc)
	f, err := ParseFingerprint(raw)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func goodTimings() Timings {
	return Timings{"backup_started": "1000", "backup_finished": "1030", "restore_started": "1300", "restore_ready": "1400", "backup_dir": "/srv/dr/backup",
		"backup_region": "eu-west-1", "deployment_region": "eu-west-1", "key_id": "0123456789abcdef", "base_bytes": "123456", "wal_segments": "4",
		"archive_timeout": "60", "check_migrate_status": "PASS", "check_migrate_up": "PASS",
		"check_drill_test": "PASS", "check_cleanup": "PASS", "commit": "abc1234"}
}

func goodDrill() DrillResult {
	return DrillResult{Database: "m8_delivery_x", DisasterAt: 1290, LastRestoredHeartbeatAt: 1240, HeartbeatsWritten: 75, HeartbeatsRestored: 50, SmokeFinishedAt: 1450,
		Smoke: []Check{{Name: "active_release_served_from_stored_ir", Result: "PASS"}}}
}

func failed(r Report) []string {
	out := []string{}
	for _, c := range r.Checks {
		if c.Result != "PASS" {
			out = append(out, c.Name)
		}
	}
	return out
}

func TestReportPassesOnlyWithCompleteMatchingEvidence(t *testing.T) {
	source := fingerprint(t, nil)
	restored := fingerprint(t, func(d map[string]any) { d["taken_at"] = "2026-12-03T10:05:00.000000Z" })
	r := BuildReport(goodTimings(), source, restored, goodDrill(), time.Unix(2000, 0))
	if r.Result != "PASS" || len(failed(r)) != 0 {
		t.Fatalf("complete evidence failed: %v", failed(r))
	}
	if r.Measured.RPOSeconds != 50 || r.Measured.RTOSeconds != 160 || r.Phases.Restore != 100 || r.Backup.Region != "eu-west-1" || r.Residency.Conflicts != 0 {
		t.Fatalf("measures: %+v %+v %+v", r.Measured, r.Phases, r.Residency)
	}
	prom := r.Textfile()
	for _, want := range []string{"framework_dr_drill_last_run_timestamp_seconds 2000", "framework_dr_drill_last_result 1", "framework_dr_drill_rpo_seconds 50"} {
		if !strings.Contains(prom, want) {
			t.Fatalf("textfile lacks %q", want)
		}
	}

	for name, c := range map[string]struct {
		timings  func(Timings)
		restored func(map[string]any)
		drill    func(*DrillResult)
		want     string
	}{
		"rpo over objective":      {drill: func(d *DrillResult) { d.LastRestoredHeartbeatAt = d.DisasterAt - 901 }, want: "rpo_within_objective"},
		"no heartbeat restored":   {drill: func(d *DrillResult) { d.HeartbeatsRestored, d.LastRestoredHeartbeatAt = 0, 0 }, want: "rpo_within_objective"},
		"rto over objective":      {drill: func(d *DrillResult) { d.SmokeFinishedAt = 1300 + 4*3600 + 1 }, want: "rto_within_objective"},
		"archive timeout too big": {timings: func(t Timings) { t["archive_timeout"] = "600" }, want: "rpo_bound_configured"},
		"row count differs": {restored: func(d map[string]any) {
			d["tables"].([]any)[0].(map[string]any)["rows"] = map[string]any{"aaaaaaaa-0000-4000-8000-000000000001": 41}
		}, want: "restored_equals_source"},
		"audit digest differs": {restored: func(d map[string]any) {
			d["audit"].(map[string]any)["total"] = 41
		}, want: "restored_equals_source"},
		"stored ir differs": {restored: func(d map[string]any) {
			d["active_releases"].([]any)[0].(map[string]any)["body_sha256"] = strings.Repeat("4", 64)
		}, want: "restored_stored_ir_and_audit_chain"},
		"retention chain broken": {restored: func(d map[string]any) {
			d["audit"].(map[string]any)["retention"].(map[string]any)["aaaaaaaa-0000-4000-8000-000000000001"].(map[string]any)["chain_ok"] = false
		}, want: "restored_stored_ir_and_audit_chain"},
		"migrate pending":        {timings: func(t Timings) { t["check_migrate_status"] = "FAIL" }, want: "migrate_status"},
		"drill failed":           {timings: func(t Timings) { t["check_drill_test"] = "FAIL" }, want: "drill_test"},
		"cleanup failed":         {timings: func(t Timings) { t["check_cleanup"] = "FAIL" }, want: "cleanup"},
		"no smoke":               {drill: func(d *DrillResult) { d.Smoke = nil }, want: "application_smoke"},
		"smoke failed":           {drill: func(d *DrillResult) { d.Smoke[0].Result = "FAIL" }, want: "smoke_active_release_served_from_stored_ir"},
		"backup in other region": {timings: func(t Timings) { t["backup_region"] = "us-east-1" }, want: "backup_region_matches_tenant_home_regions"},
		"missing timeline":       {timings: func(t Timings) { delete(t, "restore_ready") }, want: "timeline_recorded"},
		"unencrypted":            {timings: func(t Timings) { t["key_id"] = "" }, want: "backup_encrypted"},
	} {
		tm := goodTimings()
		if c.timings != nil {
			c.timings(tm)
		}
		d := goodDrill()
		if c.drill != nil {
			c.drill(&d)
		}
		res := fingerprint(t, c.restored)
		r := BuildReport(tm, source, res, d, time.Unix(2000, 0))
		found := false
		for _, f := range failed(r) {
			found = found || f == c.want
		}
		if r.Result != "FAIL" || !found {
			t.Fatalf("%s: result %s, failed %v (want %s)", name, r.Result, failed(r), c.want)
		}
		if !strings.Contains(r.Textfile(), "framework_dr_drill_last_result 0") {
			t.Fatalf("%s: textfile reports a pass", name)
		}
	}

	// An operator may allow a cross-region backup explicitly; the conflict is still counted.
	tm := goodTimings()
	tm["backup_region"], tm["cross_region_allowed"] = "us-east-1", "true"
	if r := BuildReport(tm, source, restored, goodDrill(), time.Unix(2000, 0)); r.Result != "PASS" || r.Residency.Conflicts != 1 {
		t.Fatalf("allowed cross-region backup: %s %+v", r.Result, r.Residency)
	}
	// A database without an active release cannot prove stored-IR restoration.
	empty := fingerprint(t, func(d map[string]any) { d["active_releases"] = []any{} })
	if r := BuildReport(goodTimings(), empty, empty, goodDrill(), time.Unix(2000, 0)); r.Result != "FAIL" {
		t.Fatal("a drill without an active release passed")
	}
}

func TestCompareNamesTablesOnly(t *testing.T) {
	a := fingerprint(t, nil)
	b := fingerprint(t, func(d map[string]any) {
		d["tables"] = append(d["tables"].([]any), map[string]any{"table": "runtime.extra", "tenant_scoped": true, "rows": map[string]any{}})
		d["outbox"].(map[string]any)["inbox"] = 7
	})
	diffs := Compare(a, b)
	joined := strings.Join(diffs, ",")
	if !strings.Contains(joined, "outbox") || !strings.Contains(joined, "tables/runtime.extra (only after restore)") || strings.Contains(joined, "7") {
		t.Fatalf("diffs: %v", diffs)
	}
	if d := Compare(a, fingerprint(t, func(d map[string]any) { d["taken_at"] = "later" })); len(d) != 0 {
		t.Fatalf("taken_at compared: %v", d)
	}
	if _, err := ParseFingerprint([]byte(`{"format":"other"}`)); err == nil {
		t.Fatal("a foreign document parsed")
	}
}

func TestTimingsAreStrictKeyValueLines(t *testing.T) {
	tm, err := ReadTimings(strings.NewReader("# drill\nbackup_started=1.5\n\nkey_id=abc\n"))
	if err != nil || tm["backup_started"] != "1.5" || tm["key_id"] != "abc" {
		t.Fatal(tm, err)
	}
	for _, bad := range []string{"no equals sign\n", "Upper=1\n", "a b=1\n", "x=" + strings.Repeat("y", 513) + "\n"} {
		if _, err := ReadTimings(strings.NewReader(bad)); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

// The fingerprint SQL runs in one read-only snapshot, excludes only the heartbeat probe and
// reads no free-text columns of business data.
func TestFingerprintSQLShape(t *testing.T) {
	for _, want := range []string{"REPEATABLE READ READ ONLY", "relname = 'dr_drill_heartbeat'", "ON_ERROR_STOP", "encode(sha256(b.body), 'hex')", "audit.retention_runs", "goose_db_version"} {
		if !strings.Contains(FingerprintSQL, want) {
			t.Fatalf("fingerprint SQL lacks %q", want)
		}
	}
	if HeartbeatTable != "public.dr_drill_heartbeat" {
		t.Fatal("heartbeat table renamed without the SQL")
	}
}
