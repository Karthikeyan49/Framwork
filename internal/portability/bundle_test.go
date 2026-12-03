package portability

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func entriesOf(t *testing.T, b Bundle) map[string][]byte {
	t.Helper()
	entries, err := readArchive(archiveOf(t, b))
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func rewrite(t *testing.T, entries map[string][]byte) []byte {
	t.Helper()
	raw, err := writeArchive(entries)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// withManifest re-encodes a changed manifest canonically, so only the change under test differs.
func withManifest(t *testing.T, entries map[string][]byte, change func(*Manifest)) map[string][]byte {
	t.Helper()
	var m Manifest
	if err := json.Unmarshal(entries[ManifestPath], &m); err != nil {
		t.Fatal(err)
	}
	change(&m)
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for k, v := range entries {
		out[k] = v
	}
	out[ManifestPath] = raw
	return out
}

func setFile(t *testing.T, entries map[string][]byte, path string, body []byte) map[string][]byte {
	t.Helper()
	out := withManifest(t, entries, func(m *Manifest) {
		for i := range m.Files {
			if m.Files[i].Path == path {
				m.Files[i].SHA256, m.Files[i].Bytes = digest(body), int64(len(body))
			}
		}
	})
	out[path] = body
	return out
}

func TestExportIsDeterministicAndOpens(t *testing.T) {
	b := exportFixture(t, nil)
	again := exportFixture(t, nil)
	if !ValidHash(b.Hash()) || b.Hash() != again.Hash() || !bytes.Equal(archiveOf(t, b), archiveOf(t, again)) {
		t.Fatal("two exports of the same source differ")
	}
	m := b.Manifest()
	if m.Format != Format || m.FormatVersion != FormatVersion || m.Application.AppID != "app.procurement" || m.Application.SchemaVersion != "1.6.0" || len(m.Files) != 4 {
		t.Fatalf("manifest %+v", m)
	}
	if len(m.Dependencies.Tools) != 2 || !m.Dependencies.Tools[1].Credential || m.Dependencies.Tools[0].Credential || m.Dependencies.Tools[1].Contract.Approval != "REQUIRED" {
		t.Fatalf("tool dependencies %+v", m.Dependencies.Tools)
	}
	if strings.Join(m.Dependencies.ApprovalRoles, ",") != "admin,owner" || strings.Join(m.Dependencies.LocalActivities, ",") != "local.noop" {
		t.Fatalf("dependencies %+v", m.Dependencies)
	}
	for _, forbidden := range []string{tenantA, "vendors.example.com", "notify_credential", "secret_ref", "exported_at"} {
		for path, body := range b.HashedPart() {
			if strings.Contains(string(body), forbidden) {
				t.Fatalf("hashed entry %s carries deployment or time data %q", path, forbidden)
			}
		}
	}
	opened, err := Open(archiveOf(t, b), b.Hash())
	if err != nil {
		t.Fatal("open", err)
	}
	if opened.Hash() != b.Hash() || !bytes.Equal(opened.ManifestJSON(), b.ManifestJSON()) || opened.Program().Hash() != b.Program().Hash() {
		t.Fatal("open changed the bundle")
	}
	// Negative control of the pin: the same archive pinned to another hash is refused.
	if code := refusalCode(func() error { _, err := Open(archiveOf(t, b), strings.Repeat("0", 64)); return err }()); code != CodeHashMismatch {
		t.Fatal("wrong pin accepted:", code)
	}
}

func TestProvenanceIsOutsideTheHashedPart(t *testing.T) {
	first := exportFixture(t, &Provenance{ExportedAt: "2026-12-03T10:00:00Z", SourceRevision: 3})
	second := exportFixture(t, &Provenance{ExportedAt: "2026-12-04T11:30:00Z", SourceRevision: 9})
	none := exportFixture(t, nil)
	if first.Hash() != second.Hash() || first.Hash() != none.Hash() {
		t.Fatal("provenance changed the bundle hash")
	}
	if bytes.Equal(archiveOf(t, first), archiveOf(t, second)) {
		t.Fatal("control: the archives should differ in their unhashed provenance")
	}
	for _, b := range []Bundle{first, second} {
		if _, err := Open(archiveOf(t, b), none.Hash()); err != nil {
			t.Fatal("bundle with provenance refused", err)
		}
	}
	entries := entriesOf(t, first)
	entries[ProvenancePath] = []byte(`{"exported_at":"yesterday","source_revision":3}`)
	if code := refusalCode(func() error { _, err := Open(rewrite(t, entries), ""); return err }()); code != CodeArchiveInvalid {
		t.Fatal("malformed provenance accepted:", code)
	}
}

// The round trip of the brief: export -> import -> export is byte-identical in the hashed part,
// in the same application and across a remap into another application and back.
func TestRoundTripIsByteIdenticalInTheHashedPart(t *testing.T) {
	tc := toolCatalog(t)
	original := exportFixture(t, &Provenance{ExportedAt: time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)})
	reexport := func(b Bundle, target Target, catalog Target) Bundle {
		t.Helper()
		opened, err := Open(archiveOf(t, b), b.Hash())
		if err != nil {
			t.Fatal("open", err)
		}
		plan, err := PlanImport(context.Background(), opened, target)
		if err != nil {
			t.Fatal("import", err)
		}
		out, err := Export(plan.Source, compileSource(t, plan.Source, catalog.Catalog), tc, nil)
		if err != nil {
			t.Fatal("re-export", err)
		}
		return out
	}
	sameApp := Target{AppID: "app.procurement", Catalog: compileCatalog(tc, tenantB)}
	back := reexport(original, sameApp, sameApp)
	if back.Hash() != original.Hash() {
		t.Fatal("export -> import -> export changed the bundle hash")
	}
	for path, body := range original.HashedPart() {
		if !bytes.Equal(back.HashedPart()[path], body) {
			t.Fatal("hashed entry differs after the round trip:", path)
		}
	}
	moved := Target{AppID: "app.buying", Namespace: "acme.buying", Catalog: compileCatalog(tc, tenantB)}
	remapped := reexport(original, moved, moved)
	if remapped.Hash() == original.Hash() || remapped.Manifest().Application.AppID != "app.buying" || remapped.Manifest().Application.Namespace != "acme.buying" {
		t.Fatal("remap did not change the application identity")
	}
	home := Target{AppID: "app.procurement", Namespace: "example.procurement", Catalog: compileCatalog(tc, tenantA)}
	if restored := reexport(remapped, home, home); restored.Hash() != original.Hash() {
		t.Fatal("remapping there and back is not the identity")
	}
}

func TestTamperedBundlesAreRefused(t *testing.T) {
	b := exportFixture(t, nil)
	base := entriesOf(t, b)
	flip := func(body []byte) []byte {
		out := append([]byte(nil), body...)
		i := bytes.Index(out, []byte("Vendor onboarding"))
		if i < 0 {
			i = len(out) / 2
		}
		out[i] ^= 0x20
		return out
	}
	cases := []struct {
		name    string
		entries func() map[string][]byte
		pinned  bool
		code    string
	}{
		{"source byte, manifest unchanged", func() map[string][]byte {
			e := withManifest(t, base, func(*Manifest) {})
			e[SourcePath] = flip(e[SourcePath])
			return e
		}, false, CodeTampered},
		{"ir byte, manifest unchanged", func() map[string][]byte {
			e := withManifest(t, base, func(*Manifest) {})
			e[IRPath] = flip(e[IRPath])
			return e
		}, false, CodeTampered},
		{"dictionary markdown edited", func() map[string][]byte {
			e := withManifest(t, base, func(*Manifest) {})
			e[DictionaryMDPath] = append(e[DictionaryMDPath], "extra\n"...)
			return e
		}, false, CodeTampered},
		{"dictionary edited with a matching file hash", func() map[string][]byte {
			return setFile(t, base, DictionaryMDPath, append(append([]byte(nil), base[DictionaryMDPath]...), "extra\n"...))
		}, false, CodeTampered},
		{"source edited with a matching file hash", func() map[string][]byte { return setFile(t, base, SourcePath, flip(base[SourcePath])) }, false, CodeTampered},
		{"same edit with the original pin", func() map[string][]byte { return setFile(t, base, SourcePath, flip(base[SourcePath])) }, true, CodeHashMismatch},
		{"definition checksum edited", func() map[string][]byte {
			return withManifest(t, base, func(m *Manifest) { m.Definitions[0].SHA256 = strings.Repeat("a", 64) })
		}, false, CodeTampered},
		{"dependency credential flag only (not recomputable, pin catches it)", func() map[string][]byte {
			return withManifest(t, base, func(m *Manifest) { m.Dependencies.Tools[1].Credential = false })
		}, true, CodeHashMismatch},
		{"tool contract edited", func() map[string][]byte {
			return withManifest(t, base, func(m *Manifest) { m.Dependencies.Tools[1].Contract.Approval = "NONE" })
		}, false, CodeTampered},
		{"approval role dropped", func() map[string][]byte {
			return withManifest(t, base, func(m *Manifest) { m.Dependencies.ApprovalRoles = []string{"owner"} })
		}, false, CodeTampered},
		{"ir hash claim edited", func() map[string][]byte {
			return withManifest(t, base, func(m *Manifest) { m.Compiler.IRHash = strings.Repeat("b", 64) })
		}, false, CodeIRInvalid},
		{"compiler version claim edited", func() map[string][]byte {
			return withManifest(t, base, func(m *Manifest) { m.Compiler.CompilerVersion = "1.5.0" })
		}, false, CodeTampered},
		{"unlisted extra entry", func() map[string][]byte {
			e := withManifest(t, base, func(m *Manifest) { m.Files = m.Files[1:] })
			return e
		}, false, CodeTampered},
		{"listed file missing", func() map[string][]byte {
			e := withManifest(t, base, func(*Manifest) {})
			delete(e, DictionaryJSONPath)
			return e
		}, false, CodeTampered},
		{"manifest not canonical (indented)", func() map[string][]byte {
			e := withManifest(t, base, func(*Manifest) {})
			var buf bytes.Buffer
			_ = json.Indent(&buf, e[ManifestPath], "", " ")
			e[ManifestPath] = buf.Bytes()
			return e
		}, false, CodeManifestInvalid},
		{"manifest with an unknown member", func() map[string][]byte {
			e := withManifest(t, base, func(*Manifest) {})
			e[ManifestPath] = append([]byte(`{"x":1,`), e[ManifestPath][1:]...)
			return e
		}, false, CodeManifestInvalid},
		{"manifest with a duplicated member", func() map[string][]byte {
			e := withManifest(t, base, func(*Manifest) {})
			e[ManifestPath] = append([]byte(`{"format":"other",`), e[ManifestPath][1:]...)
			return e
		}, false, CodeManifestInvalid},
		{"no manifest", func() map[string][]byte {
			e := withManifest(t, base, func(*Manifest) {})
			e[ManifestPath] = []byte("{}")
			return e
		}, false, CodeManifestInvalid},
	}
	// Negative control: the untouched entries, rewritten, still open with the original pin.
	if _, err := Open(rewrite(t, withManifest(t, base, func(*Manifest) {})), b.Hash()); err != nil {
		t.Fatal("control refused:", err)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pin := ""
			if tc.pinned {
				pin = b.Hash()
			}
			_, err := Open(rewrite(t, tc.entries()), pin)
			if code := refusalCode(err); code != tc.code {
				t.Fatalf("got %q, want %q", code, tc.code)
			}
		})
	}
}

func TestIncompatibleVersionsAreRefused(t *testing.T) {
	base := entriesOf(t, exportFixture(t, nil))
	for _, tc := range []struct {
		name   string
		change func(*Manifest)
		code   string
	}{
		{"next major format", func(m *Manifest) { m.FormatVersion = "2.0.0" }, CodeFormatUnsupported},
		{"newer minor format", func(m *Manifest) { m.FormatVersion = "1.1.0" }, CodeFormatUnsupported},
		{"malformed format version", func(m *Manifest) { m.FormatVersion = "1.0" }, CodeFormatUnsupported},
		{"leading zero format version", func(m *Manifest) { m.FormatVersion = "1.00.0" }, CodeFormatUnsupported},
		{"other format", func(m *Manifest) { m.Format = "some-other-bundle" }, CodeFormatUnsupported},
		{"unknown schema version", func(m *Manifest) { m.Application.SchemaVersion = "1.7.0" }, CodeSchemaUnsupported},
		{"unknown IR version", func(m *Manifest) { m.Compiler.IRVersion = "9.0.0" }, CodeIRUnsupported},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Open(rewrite(t, withManifest(t, base, tc.change)), "")
			if code := refusalCode(err); code != tc.code {
				t.Fatalf("got %q, want %q", code, tc.code)
			}
		})
	}
	// Negative control: a later patch of the same format is readable (structure unchanged).
	if code := Compatible(func() Manifest {
		var m Manifest
		_ = json.Unmarshal(base[ManifestPath], &m)
		m.FormatVersion = "1.0.3"
		return m
	}()); code != "" {
		t.Fatal("patch version refused:", code)
	}
}

func tarOf(t *testing.T, headers []*tar.Header, bodies [][]byte, compress bool) []byte {
	t.Helper()
	var out bytes.Buffer
	var w = &out
	var zw *gzip.Writer
	var tw *tar.Writer
	if compress {
		zw = gzip.NewWriter(w)
		tw = tar.NewWriter(zw)
	} else {
		tw = tar.NewWriter(w)
	}
	for i, h := range headers {
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if len(bodies[i]) > 0 {
			if _, err := tw.Write(bodies[i]); err != nil {
				t.Fatal(err)
			}
		}
	}
	_ = tw.Close()
	if zw != nil {
		_ = zw.Close()
	}
	return out.Bytes()
}

func TestArchiveShapeIsStrict(t *testing.T) {
	b := exportFixture(t, nil)
	base := entriesOf(t, b)
	reg := func(name string, body []byte) *tar.Header {
		return &tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0o644, Size: int64(len(body))}
	}
	manifest := base[ManifestPath]
	cases := map[string][]byte{
		"empty":     {},
		"not a tar": []byte("hello, this is not an archive at all, but it is long enough to look like one"),
		"path traversal name": tarOf(t, []*tar.Header{reg(ManifestPath, manifest), reg("../source.json", base[SourcePath])},
			[][]byte{manifest, base[SourcePath]}, true),
		"directory prefix": tarOf(t, []*tar.Header{reg("bundle/manifest.json", manifest)}, [][]byte{manifest}, true),
		"symlink": tarOf(t, []*tar.Header{reg(ManifestPath, manifest), {Typeflag: tar.TypeSymlink, Name: SourcePath, Linkname: "/etc/passwd"}},
			[][]byte{manifest, nil}, true),
		"duplicate entry":          tarOf(t, []*tar.Header{reg(ManifestPath, manifest), reg(ManifestPath, manifest)}, [][]byte{manifest, manifest}, true),
		"trailing data after gzip": append(archiveOf(t, b), 0x1f, 0x8b, 0, 0),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if code := refusalCode(func() error { _, err := Open(raw, ""); return err }()); code != CodeArchiveInvalid {
				t.Fatalf("got %q", code)
			}
		})
	}
	// An uncompressed archive of the same entries is accepted (negative control of the gzip checks).
	headers, bodies := []*tar.Header{}, [][]byte{}
	for _, path := range []string{ManifestPath, DictionaryJSONPath, DictionaryMDPath, IRPath, SourcePath} {
		headers, bodies = append(headers, reg(path, base[path])), append(bodies, base[path])
	}
	if _, err := Open(tarOf(t, headers, bodies, false), b.Hash()); err != nil {
		t.Fatal("plain tar refused:", err)
	}
	// A decompression bomb: a small archive whose entry expands beyond its limit.
	zeros := make([]byte, 5<<20)
	bomb := tarOf(t, []*tar.Header{reg(IRPath, zeros)}, [][]byte{zeros}, true)
	if len(bomb) > MaxArchiveBytes {
		t.Fatal("bomb fixture is not small", len(bomb))
	}
	if code := refusalCode(func() error { _, err := Open(bomb, ""); return err }()); code != CodeTooLarge {
		t.Fatal("bomb:", code)
	}
	if code := refusalCode(func() error { _, err := Open(make([]byte, MaxArchiveBytes+1), ""); return err }()); code != CodeTooLarge {
		t.Fatal("oversized archive:", code)
	}
}

func TestExportRefusesAProgramOfAnotherSource(t *testing.T) {
	tc := toolCatalog(t)
	source := fixtureSource(t)
	program := compileSource(t, source, compileCatalog(tc, tenantA))
	var doc map[string]any
	_ = json.Unmarshal(source.JSON(), &doc)
	doc["app_id"] = "app.other"
	raw, _ := json.Marshal(doc)
	if _, err := Export(parse(t, raw), program, tc, nil); err == nil {
		t.Fatal("a program was exported with a source it was not compiled from")
	}
	// The pinned tool must be in the export catalog.
	if _, err := Export(source, program, toolCatalog(t, lookupTool()), nil); err == nil {
		t.Fatal("exported without the pinned tool's definition")
	}
	if _, err := Export(source, program, tc, &Provenance{ExportedAt: "not a time"}); err == nil {
		t.Fatal("invalid provenance accepted")
	}
}
