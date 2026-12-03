package main

import (
	"io"
	"strings"
	"testing"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/audit"
)

func TestParseRequiresExplicitTerms(t *testing.T) {
	dir := t.TempDir()
	tenantID := "11111111-2222-4333-8444-555555555555"
	good := [][]string{
		{"residency", "get", "-tenant", tenantID, "-operator", "T-1"},
		{"residency", "set", "-tenant", tenantID, "-operator", "T-1", "-region", "eu-west-1", "-expected-revision", "0"},
		{"retention", "set", "-tenant", tenantID, "-operator", "T-1", "-days", "365", "-legal-hold", "-expected-revision", "2"},
		{"retention", "run", "-tenant", tenantID, "-operator", "T-1", "-archive-dir", dir, "-batch", "10000", "-max-batches", "3"},
		{"retention", "run", "-tenant", tenantID, "-operator", "T-1", "-dry-run"},
		{"retention", "verify", "-archive-dir", dir},
	}
	for _, args := range good {
		if _, err := parse(args, io.Discard); err != nil {
			t.Fatalf("%v rejected: %v", args, err)
		}
	}
	bad := [][]string{
		{},
		{"residency"},
		{"residency", "delete", "-tenant", tenantID, "-operator", "T-1"},
		{"residency", "get", "-tenant", "not-a-uuid", "-operator", "T-1"},
		{"residency", "get", "-tenant", tenantID},
		{"residency", "get", "-tenant", tenantID, "-operator", "has space"},
		{"residency", "set", "-tenant", tenantID, "-operator", "T-1", "-region", "eu-west-1"},
		{"residency", "set", "-tenant", tenantID, "-operator", "T-1", "-region", "EU", "-expected-revision", "0"},
		{"retention", "set", "-tenant", tenantID, "-operator", "T-1", "-days", "364", "-expected-revision", "0"},
		{"retention", "set", "-tenant", tenantID, "-operator", "T-1", "-days", "365"},
		{"retention", "run", "-tenant", tenantID, "-operator", "T-1"},
		{"retention", "run", "-tenant", tenantID, "-operator", "T-1", "-archive-dir", dir, "-batch", "10001"},
		{"retention", "run", "-tenant", tenantID, "-operator", "T-1", "-archive-dir", dir + "/missing"},
		{"retention", "run", "-tenant", tenantID, "-operator", "T-1", "-archive-dir", dir, "-max-batches", "0"},
		{"retention", "verify"},
		{"residency", "get", "-tenant", tenantID, "-operator", "T-1", "extra"},
	}
	for _, args := range bad {
		if _, err := parse(args, io.Discard); err == nil {
			t.Fatalf("%v accepted", args)
		}
	}
}

func TestVerifyRunsOffline(t *testing.T) {
	const tenantID = "11111111-2222-4333-8444-555555555555"
	dir := t.TempDir()
	args := []string{"retention", "verify", "-archive-dir", dir}
	var out strings.Builder
	noDB := func(string) string { return "" }
	if err := run(args, noDB, &out, io.Discard); err == nil || !strings.Contains(out.String(), "no archive manifests found") {
		t.Fatal("empty archive directory verified", out.String(), err)
	}
	plan := audit.RetentionPlan{TenantID: tenantID, Seq: 1, Cutoff: time.Unix(20, 0), ThroughAt: time.Unix(10, 0),
		ThroughID: "66666666-7777-4888-9999-000000000000", Lines: [][]byte{[]byte(`{"fixture":true}`)}, PolicyRevision: 1, RetentionDays: 365}
	plan.ArchiveSHA256 = audit.ArchiveDigest(plan.Lines)
	if _, err := audit.WriteArchive(dir, plan); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := run(args, noDB, &out, io.Discard); err != nil || !strings.Contains(out.String(), `"archives": 1`) {
		t.Fatal(out.String(), err)
	}
	if err := run([]string{"residency", "get", "-tenant", tenantID, "-operator", "T-1"}, noDB, &out, io.Discard); err == nil {
		t.Fatal("ran without an operator database URL")
	}
}
