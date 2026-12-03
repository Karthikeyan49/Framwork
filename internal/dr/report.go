package dr

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	ReportFormat = "framework-dr-drill-report-v1"
	// Objectives of the proposed production DR gate (M9R remediation plan).
	RPOObjectiveSeconds = 15 * 60
	RTOObjectiveSeconds = 4 * 60 * 60
	Method              = "pg_basebackup (tar, -X none) + continuous WAL archiving (archive_timeout) shipped encrypted; point-in-time recovery to the end of the shipped WAL into a fresh stack"
	EncryptionFormat    = "framework-dr-enc-v1 (AES-256-GCM, 1 MiB chunks, HKDF-SHA256 per-file key)"
)

// Timings is the key=value file the drill script writes (timings.env). Times are Unix
// seconds (fractions allowed); other values are labels, counts or PASS/FAIL.
type Timings map[string]string

var timingKey = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// ReadTimings parses timings.env strictly: one key=value per line, no quoting, no shell.
func ReadTimings(r io.Reader) (Timings, error) {
	t := Timings{}
	s := bufio.NewScanner(r)
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if _, duplicate := t[k]; duplicate || !ok || !timingKey.MatchString(k) || len(v) > 512 {
			return nil, errors.New("timings file has a malformed line")
		}
		t[k] = v
	}
	return t, s.Err()
}

func (t Timings) seconds(key string) (float64, bool) {
	v, err := strconv.ParseFloat(t[key], 64)
	return v, err == nil && v > 0 && !math.IsInf(v, 0)
}

// DrillResult is what the drill's Go test writes (drill.json): the RPO probe and the
// application smoke against the restored stack.
type DrillResult struct {
	Database                string  `json:"database"`
	DisasterAt              float64 `json:"disaster_at"`
	LastRestoredHeartbeatAt float64 `json:"last_restored_heartbeat_at"`
	HeartbeatsWritten       int64   `json:"heartbeats_written"`
	HeartbeatsRestored      int64   `json:"heartbeats_restored"`
	SmokeFinishedAt         float64 `json:"smoke_finished_at"`
	Smoke                   []Check `json:"smoke"`
}

type Check struct {
	Name   string `json:"name"`
	Result string `json:"result"`
	Detail string `json:"detail,omitempty"`
}

type Report struct {
	Format     string    `json:"format"`
	Result     string    `json:"result"`
	Generated  time.Time `json:"generated_at"`
	Commit     string    `json:"commit,omitempty"`
	RunID      string    `json:"run_id,omitempty"`
	Method     string    `json:"method"`
	Database   string    `json:"database"`
	Backup     Backup    `json:"backup"`
	Objectives Measures  `json:"objectives"`
	Measured   Measures  `json:"measured"`
	Phases     Phases    `json:"phases_seconds"`
	Residency  Residency `json:"residency"`
	Population struct {
		TenantRows     int64 `json:"tenant_rows"`
		AuditEntries   int64 `json:"audit_entries"`
		ActiveReleases int   `json:"active_releases"`
	} `json:"population"`
	Checks []Check `json:"checks"`
}

type Backup struct {
	Location         string `json:"location"`
	Region           string `json:"region"`
	DeploymentRegion string `json:"deployment_region"`
	Encryption       string `json:"encryption"`
	KeyID            string `json:"key_id"`
	BaseBytes        int64  `json:"base_bytes"`
	WALSegments      int64  `json:"wal_segments"`
	ArchiveTimeout   int64  `json:"archive_timeout_seconds"`
}

type Measures struct {
	RPOSeconds float64 `json:"rpo_seconds"`
	RTOSeconds float64 `json:"rto_seconds"`
}

type Phases struct {
	Backup  float64 `json:"base_backup"`
	Restore float64 `json:"restore_to_promoted"`
	Verify  float64 `json:"verify_and_smoke"`
}

type Residency struct {
	TenantsByRegion    map[string]int64 `json:"tenants_by_home_region"`
	Conflicts          int64            `json:"tenants_outside_backup_region"`
	CrossRegionAllowed bool             `json:"cross_region_backup_allowed"`
}

// BuildReport combines the drill's evidence into the report. Every check must PASS for the
// report to PASS; a missing input is a FAIL, never a skip.
func BuildReport(t Timings, source, restored Fingerprint, drill DrillResult, now time.Time) Report {
	r := Report{Format: ReportFormat, Generated: now.UTC(), Commit: t["commit"], RunID: t["run_id"], Method: Method, Database: source.Database,
		Objectives: Measures{RPOSeconds: RPOObjectiveSeconds, RTOSeconds: RTOObjectiveSeconds}, Checks: []Check{}}
	r.Backup = Backup{Location: t["backup_dir"], Region: t["backup_region"], DeploymentRegion: t["deployment_region"], Encryption: EncryptionFormat, KeyID: t["key_id"]}
	r.Backup.BaseBytes, _ = strconv.ParseInt(t["base_bytes"], 10, 64)
	r.Backup.WALSegments, _ = strconv.ParseInt(t["wal_segments"], 10, 64)
	r.Backup.ArchiveTimeout, _ = strconv.ParseInt(t["archive_timeout"], 10, 64)
	check := func(name string, ok bool, detail string) {
		result := "PASS"
		if !ok {
			result = "FAIL"
		}
		r.Checks = append(r.Checks, Check{Name: name, Result: result, Detail: detail})
	}
	backupStart, ok1 := t.seconds("backup_started")
	backupEnd, ok2 := t.seconds("backup_finished")
	restoreStart, ok3 := t.seconds("restore_started")
	restoreReady, ok4 := t.seconds("restore_ready")
	check("timeline_recorded", ok1 && ok2 && ok3 && ok4 && backupEnd >= backupStart && drill.DisasterAt >= backupEnd &&
		restoreStart >= drill.DisasterAt && restoreReady >= restoreStart && drill.SmokeFinishedAt >= restoreReady, "")
	r.Phases = Phases{Backup: round(backupEnd - backupStart), Restore: round(restoreReady - restoreStart), Verify: round(drill.SmokeFinishedAt - restoreReady)}

	// RPO: the newest heartbeat committed before the declared disaster that survived the
	// restore. RTO starts at the declared disaster and ends after migration and smoke checks.
	rpoOK := drill.HeartbeatsRestored > 0 && drill.HeartbeatsRestored <= drill.HeartbeatsWritten &&
		drill.LastRestoredHeartbeatAt > 0 && drill.LastRestoredHeartbeatAt <= drill.DisasterAt
	rpo := drill.DisasterAt - drill.LastRestoredHeartbeatAt
	if rpoOK {
		r.Measured.RPOSeconds = round(rpo)
	}
	rto := drill.SmokeFinishedAt - drill.DisasterAt
	r.Measured.RTOSeconds = round(rto)
	check("rpo_within_objective", rpoOK && rpo <= RPOObjectiveSeconds,
		fmt.Sprintf("measured %.1fs (objective %ds); %d of %d heartbeats restored", r.Measured.RPOSeconds, RPOObjectiveSeconds, drill.HeartbeatsRestored, drill.HeartbeatsWritten))
	check("rpo_bound_configured", r.Backup.ArchiveTimeout > 0 && r.Backup.ArchiveTimeout <= RPOObjectiveSeconds/2, fmt.Sprintf("archive_timeout %ds", r.Backup.ArchiveTimeout))
	check("rto_within_objective", drill.DisasterAt > 0 && rto > 0 && rto <= RTOObjectiveSeconds,
		fmt.Sprintf("measured %.1fs (objective %ds)", r.Measured.RTOSeconds, RTOObjectiveSeconds))
	check("backup_encrypted", r.Backup.KeyID != "" && r.Backup.BaseBytes > 0 && r.Backup.WALSegments > 0, "")

	diffs := Compare(source, restored)
	check("restored_equals_source", source.Database != "" && source.Database == restored.Database &&
		source.Database == drill.Database && len(diffs) == 0, strings.Join(diffs, ", "))
	for _, side := range []struct {
		name string
		f    Fingerprint
	}{{"source", source}, {"restored", restored}} {
		problems := side.f.Invariants()
		check(side.name+"_stored_ir_and_audit_chain", side.f.Database != "" && len(problems) == 0, strings.Join(problems, "; "))
	}
	check("active_releases_restored_byte_identical", len(source.ActiveReleases) > 0 && sameJSON(source.raw["active_releases"], restored.raw["active_releases"]),
		fmt.Sprintf("%d active release(s); restore never compiles: the bytes are compared, not rebuilt", len(source.ActiveReleases)))
	for _, key := range []string{"check_migrate_status", "check_migrate_up", "check_drill_test", "check_cleanup"} {
		check(strings.TrimPrefix(key, "check_"), t[key] == "PASS", t[key])
	}
	if len(drill.Smoke) == 0 {
		check("application_smoke", false, "no smoke result")
	}
	for _, s := range drill.Smoke {
		check("smoke_"+s.Name, s.Result == "PASS", s.Detail)
	}

	r.Residency = Residency{TenantsByRegion: source.Residency, CrossRegionAllowed: t["cross_region_allowed"] == "true"}
	if r.Residency.TenantsByRegion == nil {
		r.Residency.TenantsByRegion = map[string]int64{}
	}
	regions := make([]string, 0, len(source.Residency))
	for region := range source.Residency {
		regions = append(regions, region)
	}
	sort.Strings(regions)
	for _, region := range regions {
		if region != r.Backup.Region {
			r.Residency.Conflicts += source.Residency[region]
		}
	}
	check("backup_location_recorded", r.Backup.Location != "" && r.Backup.Region != "", r.Backup.Region)
	check("backup_region_matches_tenant_home_regions", r.Residency.Conflicts == 0 || r.Residency.CrossRegionAllowed,
		fmt.Sprintf("%d tenant(s) with another home region", r.Residency.Conflicts))

	r.Population.TenantRows, r.Population.AuditEntries, r.Population.ActiveReleases = source.TenantRows(), source.Audit.Total, len(source.ActiveReleases)
	r.Result = "PASS"
	for _, c := range r.Checks {
		if c.Result != "PASS" {
			r.Result = "FAIL"
		}
	}
	return r
}

func round(v float64) float64 {
	if v < 0 || math.IsNaN(v) {
		return 0
	}
	return math.Round(v*10) / 10
}

// Textfile renders the drill metrics for the node exporter textfile collector, which is how
// the "DR drill age" alert reads the last successful drill (infra/otel/alerts.yaml).
func (r Report) Textfile() string {
	pass := 0
	if r.Result == "PASS" {
		pass = 1
	}
	var b strings.Builder
	b.WriteString("# HELP framework_dr_drill_last_run_timestamp_seconds Unix time of the last DR drill report.\n")
	b.WriteString("# TYPE framework_dr_drill_last_run_timestamp_seconds gauge\n")
	fmt.Fprintf(&b, "framework_dr_drill_last_run_timestamp_seconds %d\n", r.Generated.Unix())
	b.WriteString("# HELP framework_dr_drill_last_result Whether the last DR drill passed (1) or failed (0).\n")
	b.WriteString("# TYPE framework_dr_drill_last_result gauge\n")
	fmt.Fprintf(&b, "framework_dr_drill_last_result %d\n", pass)
	b.WriteString("# HELP framework_dr_drill_rpo_seconds Measured RPO of the last DR drill.\n")
	b.WriteString("# TYPE framework_dr_drill_rpo_seconds gauge\n")
	fmt.Fprintf(&b, "framework_dr_drill_rpo_seconds %g\n", r.Measured.RPOSeconds)
	b.WriteString("# HELP framework_dr_drill_rto_seconds Measured RTO of the last DR drill.\n")
	b.WriteString("# TYPE framework_dr_drill_rto_seconds gauge\n")
	fmt.Fprintf(&b, "framework_dr_drill_rto_seconds %g\n", r.Measured.RTOSeconds)
	return b.String()
}

// ReadDrillDir loads the inputs of a report from the drill directory.
func ReadDrillDir(dir string) (Timings, Fingerprint, Fingerprint, DrillResult, error) {
	var drill DrillResult
	f, err := os.Open(filepath.Join(dir, "timings.env"))
	if err != nil {
		return nil, Fingerprint{}, Fingerprint{}, drill, errors.New("timings.env missing")
	}
	timings, err := ReadTimings(f)
	f.Close()
	if err != nil {
		return nil, Fingerprint{}, Fingerprint{}, drill, err
	}
	load := func(name string) (Fingerprint, error) {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return Fingerprint{}, errors.New(name + " missing")
		}
		return ParseFingerprint(raw)
	}
	source, err := load("source.json")
	if err != nil {
		return timings, Fingerprint{}, Fingerprint{}, drill, err
	}
	restored, err := load("restored.json")
	if err != nil {
		return timings, source, Fingerprint{}, drill, err
	}
	raw, err := os.ReadFile(filepath.Join(dir, "drill.json"))
	if err != nil || json.Unmarshal(raw, &drill) != nil {
		return timings, source, restored, DrillResult{}, errors.New("drill.json missing or malformed")
	}
	return timings, source, restored, drill, nil
}
