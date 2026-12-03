package audit

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testPlan(seq int64, previous string, lines ...string) RetentionPlan {
	p := RetentionPlan{TenantID: "11111111-2222-4333-8444-555555555555", Seq: seq, Cutoff: time.Date(2025, 1, 2, 3, 4, 5, 123456000, time.UTC),
		ThroughAt: time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC), ThroughID: "66666666-7777-4888-9999-000000000000", PreviousRunHash: previous, PolicyRevision: 3, RetentionDays: 365}
	for _, l := range lines {
		p.Lines = append(p.Lines, []byte(l))
	}
	p.ArchiveSHA256 = ArchiveDigest(p.Lines)
	return p
}

// The archive digest is the SHA-256 of the file bytes, which is what audit.apply_retention
// computes with string_agg(to_jsonb(e)::text || chr(10)).
func TestArchiveDigestIsTheFileDigest(t *testing.T) {
	lines := [][]byte{[]byte(`{"a": 1}`), []byte(`{"b": 2}`)}
	sum := sha256.Sum256([]byte("{\"a\": 1}\n{\"b\": 2}\n"))
	if ArchiveDigest(lines) != hex.EncodeToString(sum[:]) {
		t.Fatal("digest is not the digest of the newline-terminated lines")
	}
	empty := sha256.Sum256(nil)
	if ArchiveDigest(nil) != hex.EncodeToString(empty[:]) {
		t.Fatal("empty digest")
	}
}

// The manifest hash must match the database ledger formula and cover the archive boundary and policy.
func TestRunHashMatchesTheDatabaseFormula(t *testing.T) {
	cutoff := time.Date(2025, 1, 2, 3, 4, 5, 123456000, time.UTC)
	m := ArchiveManifest{TenantID: "t", Seq: 1, Cutoff: cutoff, ThroughAt: cutoff.Add(-time.Second), ThroughID: "id",
		EntryCount: 3, ArchiveSHA256: strings.Repeat("a", 64), PolicyRevision: 2, RetentionDays: 365}
	text := "audit-retention-v1||t|1|1735787045123456|1735787044123456|id|3|" + m.ArchiveSHA256 + "|2|365"
	sum := sha256.Sum256([]byte(text))
	if got := m.expectedRunHash(); got != hex.EncodeToString(sum[:]) {
		t.Fatalf("run hash formula changed: %s", got)
	}
	for _, change := range []func(*ArchiveManifest){
		func(x *ArchiveManifest) { x.PreviousRunHash = strings.Repeat("b", 64) },
		func(x *ArchiveManifest) { x.PolicyRevision++ },
		func(x *ArchiveManifest) { x.RetentionDays++ },
		func(x *ArchiveManifest) { x.ThroughAt = x.ThroughAt.Add(time.Microsecond) },
		func(x *ArchiveManifest) { x.ThroughID = "other" },
	} {
		changed := m
		change(&changed)
		if changed.expectedRunHash() == m.expectedRunHash() {
			t.Fatal("a changed manifest produced the same hash")
		}
	}
}

func TestRetentionTermsFloor(t *testing.T) {
	for days, want := range map[int]bool{0: false, 30: false, 364: false, 365: true, 3650: true, 36500: true, 36501: false} {
		if (RetentionTerms{Days: days}).Valid() != want {
			t.Fatalf("%d days valid=%v", days, !want)
		}
	}
}

func TestRefusalCodesAreClosed(t *testing.T) {
	for err, code := range map[error]string{ErrLegalHold: "LEGAL_HOLD", ErrRetentionNoPolicy: "NO_POLICY", ErrRetentionRecent: "TOO_RECENT",
		ErrArchiveMismatch: "ARCHIVE_MISMATCH", ErrRetentionSequence: "SEQUENCE", errors.New("other"): "", ErrNothingToPrune: ""} {
		if got := RefusalCode(err); got != code || !upperCode(got, 40) {
			t.Fatalf("%v -> %q", err, got)
		}
	}
}

func TestOperationsEvidenceIsBounded(t *testing.T) {
	hold := true
	good := State{RetentionRevision: 2, RetentionDays: 365, LegalHold: &hold, RetentionSeq: 4, RetentionEntries: 10000, ArchiveHash: strings.Repeat("c", 64),
		ResidencyRegion: "eu-west-1", ResidencyRevision: 1, AICrossRegion: &hold, OperatorRef: "TICKET-1", RefusalCode: "LEGAL_HOLD"}
	if _, err := encodeEntry(Entry{Action: "operator.audit_retention.applied", State: good}); err != nil {
		t.Fatal("valid operations evidence rejected", err)
	}
	for name, mutate := range map[string]func(*State){
		"days under floor":   func(s *State) { s.RetentionDays = 364 },
		"days over ceiling":  func(s *State) { s.RetentionDays = 36501 },
		"batch too large":    func(s *State) { s.RetentionEntries = 10001 },
		"negative seq":       func(s *State) { s.RetentionSeq = -1 },
		"short archive hash": func(s *State) { s.ArchiveHash = "abc" },
		"region upper case":  func(s *State) { s.ResidencyRegion = "EU-WEST" },
		"region free text":   func(s *State) { s.ResidencyRegion = "eu west; drop" },
		"region too long":    func(s *State) { s.ResidencyRegion = strings.Repeat("a", 33) },
		"negative residency": func(s *State) { s.ResidencyRevision = -1 },
	} {
		s := good
		mutate(&s)
		if _, err := encodeEntry(Entry{Action: "operator.audit_retention.applied", State: s}); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
}

func TestArchivesVerifyAndDetectTampering(t *testing.T) {
	dir := t.TempDir()
	first := testPlan(1, "", `{"id": "1"}`, `{"id": "2"}`)
	m1, err := WriteArchive(dir, first)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = WriteArchive(dir, first); err == nil {
		t.Fatal("an existing archive was overwritten")
	}
	second := testPlan(2, m1.RunHash, `{"id": "3"}`)
	m2, err := WriteArchive(dir, second)
	if err != nil {
		t.Fatal(err)
	}
	check, err := VerifyArchives(dir)
	if err != nil || check.Archives != 2 || check.Entries != 3 || len(check.Problems) != 0 {
		t.Fatalf("clean archives: %+v %v", check, err)
	}

	tamper := func(name string, edit func([]byte) []byte) []string {
		t.Helper()
		path := filepath.Join(dir, name)
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, edit(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := VerifyArchives(dir)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		return c.Problems
	}
	if p := tamper(m2.ArchiveFile, func(b []byte) []byte { return append(b, []byte("{\"id\": \"4\"}\n")...) }); len(p) == 0 {
		t.Fatal("an appended entry verified")
	}
	if p := tamper(m1.ArchiveFile, func(b []byte) []byte { b[2] ^= 1; return b }); len(p) == 0 {
		t.Fatal("a changed byte verified")
	}
	if p := tamper(m2.ArchiveFile+".manifest.json", func(b []byte) []byte {
		return []byte(strings.Replace(string(b), m1.RunHash, strings.Repeat("d", 64), 1))
	}); len(p) == 0 {
		t.Fatal("a broken chain verified")
	}
	if p := tamper(m1.ArchiveFile+".manifest.json", func(b []byte) []byte { return []byte("{}") }); len(p) == 0 {
		t.Fatal("a missing first archive verified")
	}

	// A gap in the sequence is reported.
	gapDir := t.TempDir()
	if _, err = WriteArchive(gapDir, testPlan(2, strings.Repeat("e", 64), `{"id": "9"}`)); err != nil {
		t.Fatal(err)
	}
	if c, _ := VerifyArchives(gapDir); len(c.Problems) == 0 {
		t.Fatal("an archive chain starting at seq 2 verified")
	}
	// A plan whose digest does not match its lines is never written.
	bad := testPlan(1, "", `{"id": "1"}`)
	bad.ArchiveSHA256 = strings.Repeat("0", 64)
	if _, err = WriteArchive(t.TempDir(), bad); !errors.Is(err, ErrArchiveMismatch) {
		t.Fatal("a plan with a wrong digest was archived", err)
	}
}
