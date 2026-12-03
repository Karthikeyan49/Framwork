package audit

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/jackc/pgx/v5/pgconn"
)

// Governed audit retention (ADR073). A tenant's retention policy names how many days of
// evidence must stay in audit.entries (never fewer than RetentionFloorDays) and whether a
// legal hold suspends pruning. An operator run archives the tenant's oldest batch of entries
// older than the policy cutoff into a checksummed JSON Lines file, then asks the database
// port audit.apply_retention to delete exactly that batch: the port recomputes the archive
// digest from the rows it is about to delete, refuses any difference, and appends a ledger
// row (audit.retention_runs) whose run hash chains every batch to the previous one. The run
// itself is audited in the same transaction.

const (
	RetentionFloorDays  = 365
	RetentionMaxDays    = 36500
	MaxRetentionBatch   = 10000
	ArchiveFormat       = "framework-audit-archive-v1"
	runHashVersion      = "audit-retention-v1"
	maxArchiveLineBytes = 1 << 20
	maxArchiveBytes     = 32 << 20
	maxRevision         = 9007199254740991
)

var (
	ErrRetentionInput    = errors.New("invalid retention terms")
	ErrRetentionConflict = errors.New("retention revision conflict")
	ErrRetentionNoPolicy = errors.New("AUDIT_RETENTION_NO_POLICY")
	ErrLegalHold         = errors.New("AUDIT_RETENTION_LEGAL_HOLD")
	ErrRetentionRecent   = errors.New("AUDIT_RETENTION_TOO_RECENT")
	ErrArchiveMismatch   = errors.New("AUDIT_RETENTION_ARCHIVE_MISMATCH")
	ErrRetentionSequence = errors.New("AUDIT_RETENTION_SEQUENCE")
	ErrNothingToPrune    = errors.New("no audit entries are older than the retention cutoff")
	retentionOperatorRef = regexp.MustCompile(`^[A-Za-z0-9._:/@+-]{1,64}$`)
)

// RefusalCode is the closed audit code of a refused run, or "".
func RefusalCode(err error) string {
	for _, known := range []error{ErrRetentionNoPolicy, ErrLegalHold, ErrRetentionRecent, ErrArchiveMismatch, ErrRetentionSequence} {
		if errors.Is(err, known) {
			return strings.TrimPrefix(known.Error(), "AUDIT_RETENTION_")
		}
	}
	return ""
}

type RetentionTerms struct {
	Days      int  `json:"retention_days"`
	LegalHold bool `json:"legal_hold"`
}

func (t RetentionTerms) Valid() bool {
	return t.Days >= RetentionFloorDays && t.Days <= RetentionMaxDays
}

type RetentionPolicy struct {
	RetentionTerms
	TenantID  string    `json:"tenant_id"`
	Revision  int64     `json:"revision"`
	ChangedBy string    `json:"changed_by"`
	ChangedAt time.Time `json:"changed_at"`
}

// operatorTenant locks (or reads) the tenant tuple only for the operator session.
func operatorTenant(ctx context.Context, q postgres.Executor, tenantID string, lock bool) error {
	if !optionalUUID(tenantID) || tenantID == "" {
		return ErrRetentionInput
	}
	query := `SELECT id FROM iam.tenants WHERE session_user='framework_migrator' AND id=$1`
	if lock {
		query += ` FOR UPDATE`
	}
	var id string
	return q.QueryRowContext(ctx, query, tenantID).Scan(&id)
}

const retentionColumns = `retention_days,legal_hold,revision,changed_by,changed_at`

func loadRetention(ctx context.Context, q postgres.Executor, tenantID string) (RetentionPolicy, error) {
	p := RetentionPolicy{TenantID: tenantID}
	err := q.QueryRowContext(ctx, `SELECT `+retentionColumns+` FROM control.tenant_audit_retention WHERE tenant_id=$1`, tenantID).
		Scan(&p.Days, &p.LegalHold, &p.Revision, &p.ChangedBy, &p.ChangedAt)
	return p, err
}

// OperatorRetention reads the tenant's policy (sql.ErrNoRows when there is none).
func OperatorRetention(ctx context.Context, q postgres.Executor, tenantID string) (RetentionPolicy, error) {
	if err := operatorTenant(ctx, q, tenantID, false); err != nil {
		return RetentionPolicy{}, err
	}
	return loadRetention(ctx, q, tenantID)
}

// SetRetention is the operator compare-and-set; expected 0 creates the policy. Repeating the
// current terms at the current or previous revision is an unchanged success.
func SetRetention(ctx context.Context, q postgres.Executor, tenantID string, expected int64, terms RetentionTerms, operatorRef string) (RetentionPolicy, bool, error) {
	if expected < 0 || expected >= maxRevision || !terms.Valid() || !retentionOperatorRef.MatchString(operatorRef) {
		return RetentionPolicy{}, false, ErrRetentionInput
	}
	if err := operatorTenant(ctx, q, tenantID, true); err != nil {
		return RetentionPolicy{}, false, err
	}
	current, err := loadRetention(ctx, q, tenantID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return RetentionPolicy{}, false, err
	}
	if current.Revision != 0 && (expected == current.Revision || expected == current.Revision-1) && current.RetentionTerms == terms {
		return current, false, nil
	}
	if expected != current.Revision {
		return RetentionPolicy{}, false, ErrRetentionConflict
	}
	p := RetentionPolicy{TenantID: tenantID}
	err = q.QueryRowContext(ctx, `INSERT INTO control.tenant_audit_retention(tenant_id,retention_days,legal_hold,revision,changed_by)
		VALUES($1,$2,$3,$4,$5)
		ON CONFLICT(tenant_id) DO UPDATE SET retention_days=excluded.retention_days,legal_hold=excluded.legal_hold,
		revision=excluded.revision,changed_by=excluded.changed_by,changed_at=clock_timestamp()
		RETURNING `+retentionColumns, tenantID, terms.Days, terms.LegalHold, expected+1, operatorRef).
		Scan(&p.Days, &p.LegalHold, &p.Revision, &p.ChangedBy, &p.ChangedAt)
	return p, err == nil, err
}

// RetentionPlan is one batch selected for archiving. Lines are the canonical archive text
// exactly as PostgreSQL renders to_jsonb(entry) in UTC, oldest first.
type RetentionPlan struct {
	TenantID        string
	Seq             int64
	Cutoff          time.Time
	ThroughAt       time.Time
	ThroughID       string
	Lines           [][]byte
	ArchiveSHA256   string
	PreviousRunHash string
	PolicyRevision  int64
	RetentionDays   int
}

// Count is the number of entries in the batch.
func (p RetentionPlan) Count() int64 { return int64(len(p.Lines)) }

// ArchiveDigest is the SHA-256 (hex) of the archive bytes: every line followed by "\n".
func ArchiveDigest(lines [][]byte) string {
	h := sha256.New()
	for _, l := range lines {
		h.Write(l)
		h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// expectedRunHash mirrors the chain computed by audit.apply_retention.
func (m ArchiveManifest) expectedRunHash() string {
	text := strings.Join([]string{runHashVersion, m.PreviousRunHash, m.TenantID, strconv.FormatInt(m.Seq, 10),
		strconv.FormatInt(m.Cutoff.UnixMicro(), 10), strconv.FormatInt(m.ThroughAt.UnixMicro(), 10), m.ThroughID,
		strconv.FormatInt(m.EntryCount, 10), m.ArchiveSHA256, strconv.FormatInt(m.PolicyRevision, 10), strconv.Itoa(m.RetentionDays)}, "|")
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// PlanRetention selects the oldest batch (at most limit entries) older than the policy cutoff.
// The cutoff comes from the database clock. A legal hold or a missing policy is refused here
// so that a dry run reports it too; the database port re-checks everything.
func PlanRetention(ctx context.Context, q postgres.Executor, tenantID string, limit int) (RetentionPlan, error) {
	if limit < 1 || limit > MaxRetentionBatch {
		return RetentionPlan{}, ErrRetentionInput
	}
	if err := operatorTenant(ctx, q, tenantID, false); err != nil {
		return RetentionPlan{}, err
	}
	// The canonical archive text renders timestamps in the session time zone; the port uses UTC.
	if _, err := q.ExecContext(ctx, `SET LOCAL TimeZone='UTC'`); err != nil {
		return RetentionPlan{}, err
	}
	policy, err := loadRetention(ctx, q, tenantID)
	if errors.Is(err, sql.ErrNoRows) {
		return RetentionPlan{}, ErrRetentionNoPolicy
	}
	if err != nil {
		return RetentionPlan{}, err
	}
	plan := RetentionPlan{TenantID: tenantID, PolicyRevision: policy.Revision, RetentionDays: policy.Days}
	if policy.LegalHold {
		return plan, ErrLegalHold
	}
	if err = q.QueryRowContext(ctx, `SELECT clock_timestamp()-make_interval(days=>$1::int)`, policy.Days).Scan(&plan.Cutoff); err != nil {
		return RetentionPlan{}, err
	}
	var lastSeq sql.NullInt64
	var lastHash sql.NullString
	err = q.QueryRowContext(ctx, `SELECT seq,run_hash FROM audit.retention_runs WHERE tenant_id=$1 ORDER BY seq DESC LIMIT 1`, tenantID).Scan(&lastSeq, &lastHash)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return RetentionPlan{}, err
	}
	plan.Seq, plan.PreviousRunHash = lastSeq.Int64+1, lastHash.String
	rows, err := q.QueryContext(ctx, `SELECT to_jsonb(e)::text,e.occurred_at,e.id::text FROM audit.entries e
		WHERE e.tenant_id=$1 AND e.occurred_at<$2 ORDER BY e.occurred_at,e.id LIMIT $3`, tenantID, plan.Cutoff, limit)
	if err != nil {
		return RetentionPlan{}, err
	}
	defer rows.Close()
	var totalBytes int
	for rows.Next() {
		var line string
		var at time.Time
		var id string
		if err = rows.Scan(&line, &at, &id); err != nil {
			return RetentionPlan{}, err
		}
		if len(line) > maxArchiveLineBytes || strings.ContainsAny(line, "\n\r") {
			return RetentionPlan{}, errors.New("audit entry text is not archivable")
		}
		totalBytes += len(line) + 1
		if totalBytes > maxArchiveBytes {
			break
		}
		plan.ThroughAt, plan.ThroughID = at, id
		plan.Lines = append(plan.Lines, []byte(line))
	}
	if err = rows.Err(); err != nil {
		return RetentionPlan{}, err
	}
	if len(plan.Lines) == 0 {
		return plan, ErrNothingToPrune
	}
	plan.ArchiveSHA256 = ArchiveDigest(plan.Lines)
	return plan, nil
}

// ArchiveManifest describes one archive file. It holds hashes, counts, times and the tenant
// id; the entries themselves are only in the archive file.
type ArchiveManifest struct {
	Format          string    `json:"format"`
	TenantID        string    `json:"tenant_id"`
	Seq             int64     `json:"seq"`
	Cutoff          time.Time `json:"cutoff"`
	ThroughAt       time.Time `json:"through_at"`
	ThroughID       string    `json:"through_id"`
	EntryCount      int64     `json:"entry_count"`
	ArchiveFile     string    `json:"archive_file"`
	ArchiveSHA256   string    `json:"archive_sha256"`
	PreviousRunHash string    `json:"previous_run_hash"`
	RunHash         string    `json:"run_hash"`
	PolicyRevision  int64     `json:"policy_revision"`
	RetentionDays   int       `json:"retention_days"`
}

// ArchiveName is the file name of a batch archive; the manifest adds ".manifest.json".
func ArchiveName(tenantID string, seq int64) string {
	return fmt.Sprintf("audit-%s-%09d.jsonl", tenantID, seq)
}

// Manifest builds the manifest of a plan, with the run hash the database must reproduce.
func (p RetentionPlan) Manifest() ArchiveManifest {
	m := ArchiveManifest{Format: ArchiveFormat, TenantID: p.TenantID, Seq: p.Seq, Cutoff: p.Cutoff.UTC(), ThroughAt: p.ThroughAt.UTC(), ThroughID: p.ThroughID,
		EntryCount: p.Count(), ArchiveFile: ArchiveName(p.TenantID, p.Seq), ArchiveSHA256: p.ArchiveSHA256, PreviousRunHash: p.PreviousRunHash,
		PolicyRevision: p.PolicyRevision, RetentionDays: p.RetentionDays}
	m.RunHash = m.expectedRunHash()
	return m
}

// WriteArchive durably writes the archive file and its manifest (mode 0600, fsync, exclusive publication)
// before anything is deleted. It refuses to overwrite an existing archive of the same batch.
func WriteArchive(dir string, p RetentionPlan) (ArchiveManifest, error) {
	m := p.Manifest()
	if !optionalUUID(p.TenantID) || p.TenantID == "" || p.Seq < 1 ||
		p.Count() == 0 || p.Count() > MaxRetentionBatch || ArchiveDigest(p.Lines) != p.ArchiveSHA256 {
		return ArchiveManifest{}, ErrArchiveMismatch
	}
	var body bytes.Buffer
	for _, l := range p.Lines {
		body.Write(l)
		body.WriteByte('\n')
	}
	if err := writeDurable(filepath.Join(dir, m.ArchiveFile), body.Bytes()); err != nil {
		return ArchiveManifest{}, err
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return ArchiveManifest{}, err
	}
	if err = writeDurable(filepath.Join(dir, m.ArchiveFile+".manifest.json"), append(raw, '\n')); err != nil {
		return ArchiveManifest{}, err
	}
	return m, nil
}

func writeDurable(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".audit-archive-*")
	if err != nil {
		return errors.New("archive directory is not writable")
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err = tmp.Chmod(0o600); err != nil && !isWindows() {
		tmp.Close()
		return err
	}
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return errors.New("archive write failed")
	}
	// A same-directory hard link publishes the complete file atomically and
	// fails if another operator already published this batch.
	if err = os.Link(name, path); err != nil {
		return errors.New("archive already exists or exclusive publication failed")
	}
	if !isWindows() {
		d, err := os.Open(filepath.Dir(path))
		if err != nil {
			return errors.New("archive directory cannot be synced")
		}
		defer d.Close()
		if err = d.Sync(); err != nil {
			return errors.New("archive directory cannot be synced")
		}
	}
	return nil
}

func isWindows() bool { return filepath.Separator == '\\' }

// AppliedRun is the database's record of one deleted batch.
type AppliedRun struct {
	RunHash, PreviousRunHash string
	Deleted, PolicyRevision  int64
}

// ApplyRetention calls the governed port in the caller's operator transaction. The caller
// appends its audit entry to the same transaction and commits.
func ApplyRetention(ctx context.Context, q postgres.Executor, m ArchiveManifest, operatorRef string) (AppliedRun, error) {
	if !retentionOperatorRef.MatchString(operatorRef) || m.Format != ArchiveFormat || m.EntryCount < 1 || m.EntryCount > MaxRetentionBatch {
		return AppliedRun{}, ErrRetentionInput
	}
	var run AppliedRun
	err := q.QueryRowContext(ctx, `SELECT run_hash,previous_run_hash,deleted,policy_revision FROM audit.apply_retention($1::uuid,$2,$3,$4,$5::uuid,$6,$7,$8)`,
		m.TenantID, m.Seq, m.Cutoff, m.ThroughAt, m.ThroughID, m.EntryCount, m.ArchiveSHA256, operatorRef).
		Scan(&run.RunHash, &run.PreviousRunHash, &run.Deleted, &run.PolicyRevision)
	if err != nil {
		return AppliedRun{}, retentionError(err)
	}
	if run.RunHash != m.RunHash || run.PreviousRunHash != m.PreviousRunHash || run.Deleted != m.EntryCount {
		// The port verified the digest; a different chain means the manifest is stale.
		return AppliedRun{}, ErrArchiveMismatch
	}
	return run, nil
}

func retentionError(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		for _, known := range []error{ErrRetentionNoPolicy, ErrLegalHold, ErrRetentionRecent, ErrArchiveMismatch, ErrRetentionSequence} {
			if pg.Message == known.Error() {
				return known
			}
		}
	}
	return err
}

// ArchiveCheck is the result of verifying archive files offline.
type ArchiveCheck struct {
	Archives int      `json:"archives"`
	Entries  int64    `json:"entries"`
	Problems []string `json:"problems"`
	heads    map[string]ArchiveManifest
}

// VerifyCommittedArchives also anchors the supplied tenant's archive chain to the
// committed ledger. This catches loss of the last archive and uncommitted tails.
func VerifyCommittedArchives(ctx context.Context, q postgres.Executor, dir, tenantID string) (ArchiveCheck, error) {
	check, err := VerifyArchives(dir)
	if err != nil {
		return ArchiveCheck{}, err
	}
	var seq int64
	var hash string
	err = q.QueryRowContext(ctx, `SELECT seq,run_hash FROM audit.retention_runs
		WHERE tenant_id=$1 ORDER BY seq DESC LIMIT 1`, tenantID).Scan(&seq, &hash)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return ArchiveCheck{}, err
	}
	head := check.heads[tenantID]
	if seq != head.Seq || hash != head.RunHash {
		check.Problems = append(check.Problems, "archive chain head differs from the committed retention ledger")
	}
	return check, nil
}

// VerifyArchives checks every manifest in dir: the archive file's digest and line count, the
// run hash, and per tenant a gapless sequence whose previous_run_hash links to the previous
// archive. A chain that starts above seq 1 is reported (an earlier archive is missing).
func VerifyArchives(dir string) (ArchiveCheck, error) {
	names, err := filepath.Glob(filepath.Join(dir, "audit-*.jsonl.manifest.json"))
	if err != nil {
		return ArchiveCheck{}, err
	}
	check := ArchiveCheck{Problems: []string{}, heads: map[string]ArchiveManifest{}}
	byTenant := map[string][]ArchiveManifest{}
	for _, name := range names {
		raw, err := os.ReadFile(name)
		if err != nil {
			return ArchiveCheck{}, err
		}
		var m ArchiveManifest
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		if d.Decode(&m) != nil || d.Decode(new(any)) != io.EOF || m.Format != ArchiveFormat ||
			!optionalUUID(m.TenantID) || m.TenantID == "" || m.Seq < 1 || m.EntryCount < 1 || m.EntryCount > MaxRetentionBatch ||
			m.ArchiveFile != ArchiveName(m.TenantID, m.Seq) || filepath.Base(name) != m.ArchiveFile+".manifest.json" {
			check.Problems = append(check.Problems, "invalid archive manifest")
			continue
		}
		byTenant[m.TenantID] = append(byTenant[m.TenantID], m)
	}
	if len(names) == 0 {
		check.Problems = append(check.Problems, "no archive manifests found")
	}
	tenants := make([]string, 0, len(byTenant))
	for t := range byTenant {
		tenants = append(tenants, t)
	}
	sort.Strings(tenants)
	for _, t := range tenants {
		list := byTenant[t]
		sort.Slice(list, func(i, j int) bool { return list[i].Seq < list[j].Seq })
		check.heads[t] = list[len(list)-1]
		for i, m := range list {
			label := m.ArchiveFile
			digest, lines, err := digestFile(filepath.Join(dir, m.ArchiveFile))
			switch {
			case err != nil:
				check.Problems = append(check.Problems, label+": archive file unreadable")
				continue
			case digest != m.ArchiveSHA256:
				check.Problems = append(check.Problems, label+": archive digest differs from the manifest")
			case lines != m.EntryCount:
				check.Problems = append(check.Problems, label+": entry count differs from the manifest")
			}
			if m.expectedRunHash() != m.RunHash {
				check.Problems = append(check.Problems, label+": run hash does not recompute")
			}
			if i == 0 && m.Seq != 1 {
				check.Problems = append(check.Problems, label+": archives before this sequence are missing")
			}
			if i > 0 && (m.Seq != list[i-1].Seq+1 || m.PreviousRunHash != list[i-1].RunHash) {
				check.Problems = append(check.Problems, label+": chain is broken (gap or previous hash mismatch)")
			}
			check.Archives++
			check.Entries += lines
		}
	}
	return check, nil
}

func digestFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	r := bufio.NewReaderSize(io.TeeReader(f, h), 64*1024)
	var lines int64
	for {
		_, err := r.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", 0, err
		}
		lines++
	}
	return hex.EncodeToString(h.Sum(nil)), lines, nil
}
