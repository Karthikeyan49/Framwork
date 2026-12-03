// Package portability owns the application bundle format (export, verification and import
// planning), the data dictionary and the record export encoding of ADR077 (M17). It is pure: it
// never opens a database, reads tenant data or activates anything. The API composition appends an
// imported bundle as an ordinary draft revision, which then follows the normal
// compile → candidate → approval → promotion path.
package portability

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/compiler"
	"github.com/Karthikeyan49/Framwork/internal/metadata"
	"github.com/Karthikeyan49/Framwork/internal/runtime/workflow"
	"github.com/Karthikeyan49/Framwork/internal/tools"
)

// Format names the bundle contract; FormatVersion is the version this build writes and the
// highest it reads (see Compatible).
const (
	Format        = "framework-application-bundle"
	FormatVersion = "1.0.0"
)

var errInvalidProgram = errors.New("program is not valid for its source")

// Manifest is the hashed description of a bundle. Its canonical JSON bytes are manifest.json and
// the bundle hash is their SHA-256; every other hashed file is bound by its own SHA-256 in Files.
// Nothing in it depends on the exporting tenant, actor, revision number or time.
type Manifest struct {
	Format        string               `json:"format"`
	FormatVersion string               `json:"format_version"`
	Application   ManifestApp          `json:"application"`
	Compiler      ManifestCompiler     `json:"compiler"`
	Definitions   []DefinitionChecksum `json:"definitions"`
	Dependencies  Dependencies         `json:"dependencies"`
	Files         []FileChecksum       `json:"files"`
}
type ManifestApp struct {
	AppID         string `json:"app_id"`
	Namespace     string `json:"namespace"`
	SchemaVersion string `json:"schema_version"`
	SourceHash    string `json:"source_hash"`
}
type ManifestCompiler struct {
	IRVersion       string `json:"ir_version"`
	CompilerVersion string `json:"compiler_version"`
	CatalogHash     string `json:"catalog_hash"`
	SchemaSnapshot  string `json:"schema_snapshot"`
	IRHash          string `json:"ir_hash"`
	DictionaryHash  string `json:"dictionary_hash"`
}

// DefinitionChecksum is metadata.DefinitionHash of one source definition, sorted by id.
type DefinitionChecksum struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	SHA256 string `json:"sha256"`
}
type FileChecksum struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

// Dependencies are what an application needs from the deployment that runs it. Tools and local
// activities come from the compiled plans; Credential and SandboxCredential record whether the
// exporting deployment's definition sends a credential, which the target must also be able to do.
type Dependencies struct {
	Tools           []ToolDependency `json:"tools"`
	LocalActivities []string         `json:"local_activities"`
	ApprovalRoles   []string         `json:"approval_roles"`
}
type ToolDependency struct {
	Ref               string                `json:"ref"`
	Version           string                `json:"version"`
	PinnedHash        string                `json:"pinned_hash"`
	Contract          workflow.ToolContract `json:"contract"`
	Credential        bool                  `json:"credential"`
	SandboxCredential bool                  `json:"sandbox_credential"`
}

// Provenance is the only unhashed entry. It may differ between two exports of the same
// application; it never takes part in verification beyond its own strict shape.
type Provenance struct {
	ExportedAt     string `json:"exported_at"`
	SourceRevision int64  `json:"source_revision"`
}

// Bundle is a verified, immutable bundle. It is minted only by Export and Open.
type Bundle struct {
	manifest    Manifest
	manifestRaw []byte
	hash        string
	files       map[string][]byte
	provenance  []byte
	source      metadata.Source
	program     compiler.Program
}

func (b Bundle) Hash() string              { return b.hash }
func (b Bundle) Manifest() Manifest        { return b.manifest }
func (b Bundle) ManifestJSON() []byte      { return append([]byte(nil), b.manifestRaw...) }
func (b Bundle) Source() metadata.Source   { return b.source }
func (b Bundle) Program() compiler.Program { return b.program }
func (b Bundle) File(path string) []byte   { return append([]byte(nil), b.files[path]...) }

// HashedPart returns every hashed entry (manifest and listed files) by path: the bytes that the
// round-trip guarantee covers.
func (b Bundle) HashedPart() map[string][]byte {
	out := map[string][]byte{ManifestPath: b.ManifestJSON()}
	for path, body := range b.files {
		out[path] = append([]byte(nil), body...)
	}
	return out
}

// Archive is the deterministic gzip-compressed ustar encoding of the bundle.
func (b Bundle) Archive() ([]byte, error) {
	entries := map[string][]byte{ManifestPath: b.manifestRaw}
	for path, body := range b.files {
		entries[path] = body
	}
	if len(b.provenance) > 0 {
		entries[ProvenancePath] = b.provenance
	}
	return writeArchive(entries)
}

func digest(raw []byte) string { h := sha256.Sum256(raw); return hex.EncodeToString(h[:]) }

var hashPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ValidHash reports a lowercase SHA-256 hex digest.
func ValidHash(s string) bool { return hashPattern.MatchString(s) }

// Export builds a bundle from a source and the program compiled from it with catalog (the same
// tool catalog the compile used: it supplies the credential flags of the pinned tools). The
// provenance is optional and unhashed.
func Export(source metadata.Source, program compiler.Program, catalog tools.Catalog, provenance *Provenance) (Bundle, error) {
	if !program.Valid() || !compiler.MatchesStoredSource(program, source) || len(source.JSON()) == 0 {
		return Bundle{}, errInvalidProgram
	}
	ir := program.IR()
	deps, err := dependencies(ir)
	if err != nil {
		return Bundle{}, err
	}
	for i := range deps.Tools {
		t := &deps.Tools[i]
		def, ok := catalog.Lookup(t.Ref, t.Version, t.PinnedHash)
		if !ok {
			return Bundle{}, errors.New("pinned tool is not in the export catalog")
		}
		t.Credential = def.Connector.SecretRef != ""
		t.SandboxCredential = def.Sandbox.Endpoint != nil && def.Sandbox.Endpoint.SecretRef != ""
	}
	dictionary, err := BuildDictionary(program)
	if err != nil {
		return Bundle{}, err
	}
	dictionaryJSON, err := dictionary.JSON()
	if err != nil {
		return Bundle{}, err
	}
	files := map[string][]byte{
		SourcePath:         source.JSON(),
		IRPath:             program.JSON(),
		DictionaryJSONPath: dictionaryJSON,
		DictionaryMDPath:   dictionary.Markdown(),
	}
	m := Manifest{Format: Format, FormatVersion: FormatVersion,
		Application:  ManifestApp{AppID: source.AppID(), Namespace: source.Namespace(), SchemaVersion: ir.Application.SchemaVersion, SourceHash: source.Hash()},
		Compiler:     ManifestCompiler{IRVersion: ir.IRVersion, CompilerVersion: ir.CompilerVersion, CatalogHash: ir.CatalogHash, SchemaSnapshot: ir.SchemaSnapshot, IRHash: program.Hash(), DictionaryHash: digest(dictionaryJSON)},
		Definitions:  definitionChecksums(source),
		Dependencies: deps,
		Files:        fileChecksums(files),
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return Bundle{}, err
	}
	b := Bundle{manifest: m, manifestRaw: raw, hash: digest(raw), files: files, source: source, program: program}
	if provenance != nil {
		if _, err = time.Parse(time.RFC3339, provenance.ExportedAt); err != nil || provenance.SourceRevision < 0 || provenance.SourceRevision > 1000000000 {
			return Bundle{}, errors.New("invalid provenance")
		}
		if b.provenance, err = json.Marshal(provenance); err != nil {
			return Bundle{}, err
		}
	}
	return b, nil
}

func fileChecksums(files map[string][]byte) []FileChecksum {
	out := make([]FileChecksum, 0, len(files))
	for path, body := range files {
		out = append(out, FileChecksum{Path: path, SHA256: digest(body), Bytes: int64(len(body))})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

func definitionChecksums(source metadata.Source) []DefinitionChecksum {
	var doc metadata.Document
	_ = json.Unmarshal(source.JSON(), &doc)
	out := make([]DefinitionChecksum, 0, len(doc.Definitions))
	for _, d := range doc.Definitions {
		out = append(out, DefinitionChecksum{ID: d.ID, Kind: d.Kind, SHA256: metadata.DefinitionHash(d)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// dependencies derives what the compiled plans need, sorted and de-duplicated. The credential
// flags are left false: only the exporting catalog knows them.
func dependencies(ir compiler.IR) (Dependencies, error) {
	d := Dependencies{Tools: []ToolDependency{}, LocalActivities: []string{}, ApprovalRoles: []string{}}
	tools, locals, roles := map[string]ToolDependency{}, map[string]bool{}, map[string]bool{}
	for _, plan := range ir.Workflows {
		for _, s := range plan.States {
			for _, role := range s.ApprovalRoles {
				roles[role] = true
			}
			if s.Activity == nil {
				continue
			}
			if s.Activity.LocalRef != "" {
				locals[s.Activity.LocalRef] = true
			}
			if s.Activity.ToolRef == "" {
				continue
			}
			if s.ToolContract == nil || !ValidHash(s.ToolHash) {
				// A legacy DSL 2.1.0 tool plan has no pinned contract; it cannot be exported because
				// the target could not prove it binds the same delivery semantics.
				return Dependencies{}, errors.New("tool state without a pinned contract")
			}
			dep := ToolDependency{Ref: s.Activity.ToolRef, Version: s.Activity.Version, PinnedHash: s.ToolHash, Contract: *s.ToolContract}
			key := dep.Ref + "@" + dep.Version
			if prior, seen := tools[key]; seen && prior != dep {
				return Dependencies{}, errors.New("one tool version pinned twice with different definitions")
			}
			tools[key] = dep
		}
	}
	for _, dep := range tools {
		d.Tools = append(d.Tools, dep)
	}
	sort.Slice(d.Tools, func(i, j int) bool {
		return d.Tools[i].Ref < d.Tools[j].Ref || d.Tools[i].Ref == d.Tools[j].Ref && d.Tools[i].Version < d.Tools[j].Version
	})
	for local := range locals {
		d.LocalActivities = append(d.LocalActivities, local)
	}
	sort.Strings(d.LocalActivities)
	for role := range roles {
		d.ApprovalRoles = append(d.ApprovalRoles, role)
	}
	sort.Strings(d.ApprovalRoles)
	return d, nil
}

// Open reads and verifies an archive. expectedHash, when not empty, pins the bundle: a bundle whose
// manifest hashes differently is refused before anything else is trusted. Every check after the
// manifest recomputes from the hashed bytes, so a bundle that passes is self-consistent and, when
// pinned, exactly the bundle the exporter published.
func Open(archive []byte, expectedHash string) (Bundle, error) {
	if expectedHash != "" && !ValidHash(expectedHash) {
		return Bundle{}, refuse(CodeHashMismatch)
	}
	entries, err := readArchive(archive)
	if errors.Is(err, errTooLarge) {
		return Bundle{}, refuse(CodeTooLarge)
	}
	if err != nil {
		return Bundle{}, refuse(CodeArchiveInvalid)
	}
	raw, ok := entries[ManifestPath]
	if !ok {
		return Bundle{}, refuse(CodeArchiveInvalid)
	}
	hash := digest(raw)
	if expectedHash != "" && hash != expectedHash {
		return Bundle{}, refuse(CodeHashMismatch)
	}
	m, err := decodeManifest(raw)
	if err != nil {
		return Bundle{}, refuse(CodeManifestInvalid)
	}
	if code := Compatible(m); code != "" {
		return Bundle{}, refuse(code)
	}
	files := map[string][]byte{}
	listed := map[string]bool{ManifestPath: true, ProvenancePath: true}
	for _, f := range m.Files {
		body, present := entries[f.Path]
		if !present || listed[f.Path] || digest(body) != f.SHA256 || int64(len(body)) != f.Bytes {
			return Bundle{}, refuse(CodeTampered)
		}
		listed[f.Path] = true
		files[f.Path] = body
	}
	for path := range entries {
		if !listed[path] {
			return Bundle{}, refuse(CodeTampered)
		}
	}
	for _, required := range []string{SourcePath, IRPath, DictionaryJSONPath, DictionaryMDPath} {
		if _, ok := files[required]; !ok || len(files) != 4 {
			return Bundle{}, refuse(CodeTampered)
		}
	}
	var provenance []byte
	if p, ok := entries[ProvenancePath]; ok {
		if !validProvenance(p) {
			return Bundle{}, refuse(CodeArchiveInvalid)
		}
		provenance = p
	}
	validator, err := metadata.NewValidator()
	if err != nil {
		return Bundle{}, err
	}
	source, err := validator.Parse(files[SourcePath])
	if err != nil {
		return Bundle{}, refuse(CodeSourceInvalid)
	}
	if !bytes.Equal(source.JSON(), files[SourcePath]) || source.Hash() != m.Application.SourceHash || source.AppID() != m.Application.AppID || source.Namespace() != m.Application.Namespace {
		return Bundle{}, refuse(CodeTampered)
	}
	program, err := compiler.Restore(files[IRPath], m.Compiler.IRHash, compiler.SupportedIRVersions())
	if err != nil {
		return Bundle{}, refuse(CodeIRInvalid)
	}
	ir := program.IR()
	if ir.IRVersion != m.Compiler.IRVersion || ir.CompilerVersion != m.Compiler.CompilerVersion || ir.CatalogHash != m.Compiler.CatalogHash || ir.SchemaSnapshot != m.Compiler.SchemaSnapshot || ir.Application.SchemaVersion != m.Application.SchemaVersion {
		return Bundle{}, refuse(CodeTampered)
	}
	if !compiler.MatchesStoredSource(program, source) {
		return Bundle{}, refuse(CodeIRMismatch)
	}
	if !equalJSON(definitionChecksums(source), m.Definitions) {
		return Bundle{}, refuse(CodeTampered)
	}
	deps, err := dependencies(ir)
	if err != nil {
		return Bundle{}, refuse(CodeIRInvalid)
	}
	if !sameDependencies(deps, m.Dependencies) {
		return Bundle{}, refuse(CodeTampered)
	}
	dictionary, err := BuildDictionary(program)
	if err != nil {
		return Bundle{}, refuse(CodeIRInvalid)
	}
	dictionaryJSON, err := dictionary.JSON()
	if err != nil || !bytes.Equal(dictionaryJSON, files[DictionaryJSONPath]) || !bytes.Equal(dictionary.Markdown(), files[DictionaryMDPath]) || digest(dictionaryJSON) != m.Compiler.DictionaryHash {
		return Bundle{}, refuse(CodeTampered)
	}
	return Bundle{manifest: m, manifestRaw: append([]byte(nil), raw...), hash: hash, files: files, provenance: provenance, source: source, program: program}, nil
}

// decodeManifest accepts only the canonical encoding: unknown members, duplicate or differently
// cased keys, whitespace, a different member order or trailing data all change the bytes that
// json.Marshal gives back, and are refused.
func decodeManifest(raw []byte) (Manifest, error) {
	var m Manifest
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&m); err != nil {
		return Manifest{}, err
	}
	canonical, err := json.Marshal(m)
	if err != nil || !bytes.Equal(canonical, raw) {
		return Manifest{}, errors.New("manifest is not canonical")
	}
	if m.Definitions == nil || m.Files == nil || m.Dependencies.Tools == nil || m.Dependencies.LocalActivities == nil || m.Dependencies.ApprovalRoles == nil {
		return Manifest{}, errors.New("manifest lists are required")
	}
	if !ValidHash(m.Application.SourceHash) || !ValidHash(m.Compiler.IRHash) || !ValidHash(m.Compiler.DictionaryHash) {
		return Manifest{}, errors.New("manifest hash is malformed")
	}
	return m, nil
}

func validProvenance(raw []byte) bool {
	var p Provenance
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&p) != nil {
		return false
	}
	canonical, err := json.Marshal(p)
	if err != nil || !bytes.Equal(canonical, raw) {
		return false
	}
	_, err = time.Parse(time.RFC3339, p.ExportedAt)
	return err == nil && p.SourceRevision >= 0 && p.SourceRevision <= 1000000000
}

func equalJSON(a, b any) bool {
	x, e1 := json.Marshal(a)
	y, e2 := json.Marshal(b)
	return e1 == nil && e2 == nil && bytes.Equal(x, y)
}

// sameDependencies compares everything the plans determine; the credential flags come from the
// exporting catalog and cannot be recomputed, so they are taken as declared.
func sameDependencies(derived, declared Dependencies) bool {
	if len(derived.Tools) != len(declared.Tools) {
		return false
	}
	for i := range derived.Tools {
		d, m := derived.Tools[i], declared.Tools[i]
		if d.Ref != m.Ref || d.Version != m.Version || d.PinnedHash != m.PinnedHash || d.Contract != m.Contract {
			return false
		}
	}
	return equalJSON(derived.LocalActivities, declared.LocalActivities) && equalJSON(derived.ApprovalRoles, declared.ApprovalRoles)
}
