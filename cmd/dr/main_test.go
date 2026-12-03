package main

import (
	"bytes"
	"io"
	"path/filepath"
	"strings"
	"testing"
)

func TestKeyEncryptDecryptThroughTheCommand(t *testing.T) {
	key := filepath.Join(t.TempDir(), "k")
	var id, sealed, plain bytes.Buffer
	if err := run([]string{"keygen", "-key", key}, nil, &id, io.Discard); err != nil || len(strings.TrimSpace(id.String())) != 16 {
		t.Fatal("keygen", err, id.String())
	}
	if err := run([]string{"keygen", "-key", key}, nil, io.Discard, io.Discard); err == nil {
		t.Fatal("keygen overwrote a key")
	}
	if err := run([]string{"encrypt", "-key", key}, strings.NewReader("base backup bytes"), &sealed, io.Discard); err != nil || strings.Contains(sealed.String(), "base backup") {
		t.Fatal("encrypt", err)
	}
	if err := run([]string{"decrypt", "-key", key}, bytes.NewReader(sealed.Bytes()), &plain, io.Discard); err != nil || plain.String() != "base backup bytes" {
		t.Fatal("decrypt", err, plain.String())
	}
	if err := run([]string{"encrypt"}, strings.NewReader("x"), io.Discard, io.Discard); err == nil {
		t.Fatal("encrypted without a key")
	}
	var sql bytes.Buffer
	if err := run([]string{"fingerprint-sql"}, nil, &sql, io.Discard); err != nil || !strings.Contains(sql.String(), "framework-dr-fingerprint-v1") {
		t.Fatal("fingerprint-sql", err)
	}
}

// A drill directory without evidence produces a FAIL report and a non-zero exit, never a pass.
func TestReportWithoutEvidenceFails(t *testing.T) {
	dir := t.TempDir()
	var out bytes.Buffer
	if err := run([]string{"report", "-dir", dir}, nil, &out, io.Discard); err == nil || !strings.Contains(out.String(), "DR drill FAIL") {
		t.Fatal("an empty drill passed", err, out.String())
	}
}
