package access

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/audit"
	"github.com/Karthikeyan49/Framwork/internal/compiler"
	"github.com/Karthikeyan49/Framwork/internal/identity"
	"github.com/Karthikeyan49/Framwork/internal/metadata"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/policy"
	"github.com/Karthikeyan49/Framwork/internal/portability"
	"github.com/Karthikeyan49/Framwork/internal/runtime/data"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
)

// Application portability routes (ADR077). Export and the dictionary read a stored draft revision;
// import appends a verified bundle as a new draft revision and nothing else; the record export reads
// one page of records through the ordinary preview query path.
const (
	bundleExportPattern     = "GET /v1/tenants/{tenant}/metadata/{app}/versions/{revision}/bundle"
	dictionaryPattern       = "GET /v1/tenants/{tenant}/metadata/{app}/versions/{revision}/dictionary"
	bundleImportPattern     = "POST /v1/tenants/{tenant}/metadata/{app}/imports"
	revisionExportPattern   = "GET /v1/tenants/{tenant}/preview/{app}/versions/{revision}/entities/{entity}/export"
	bindingExportPattern    = "GET /v1/tenants/{tenant}/preview/{app}/datasets/{dataset}/bindings/{binding}/entities/{entity}/export"
	importRequestBytes      = witnessRequestBytes
	exportArchiveFormatName = "application/gzip"
)

// portabilityActions maps the metadata-side routes to their policy actions.
var portabilityActions = map[string]string{
	bundleExportPattern: "bundles.export",
	dictionaryPattern:   "metadata.read",
	bundleImportPattern: "bundles.import",
}

// recordExportPatterns are the preview routes of the record export (action records.export).
var recordExportPatterns = map[string]bool{revisionExportPattern: true, bindingExportPattern: true}

var bundleImportPOST = regexp.MustCompile(`^/v1/tenants/[0-9a-f-]{36}/metadata/app\.[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*/imports$`)

func (a API) registerPortability(mux *http.ServeMux) {
	for pattern := range portabilityActions {
		mux.HandleFunc(pattern, a.serve)
	}
}

func (a API) registerRecordExport(mux *http.ServeMux) {
	for pattern := range recordExportPatterns {
		mux.HandleFunc(pattern, a.serve)
	}
}

// bundleReply is the export answer: the hash to pin, the manifest for review, and the archive.
type bundleReply struct {
	BundleHash    string          `json:"bundle_hash"`
	FormatVersion string          `json:"format_version"`
	Manifest      json.RawMessage `json:"manifest"`
	Archive       string          `json:"archive"` // standard base64 of the gzip-compressed ustar archive
	ArchiveType   string          `json:"archive_type"`
}

// importRequest is the strict import body. BundleHash is required: an import always pins the exact
// bundle its exporter published (ADR077 section 1, "signed by hash").
type importRequest struct {
	BundleHash       string `json:"bundle_hash"`
	Archive          string `json:"archive"`
	ExpectedRevision *int64 `json:"expected_revision"`
	Namespace        string `json:"namespace,omitempty"`
}

type importReply struct {
	Report   portability.ImportReport `json:"report"`
	Revision metadata.Version         `json:"revision"`
}

func (a API) portability(ctx context.Context, q postgres.Executor, r *http.Request, u identity.User, access tenant.Access, evidence *audit.Entry) (reply, error) {
	if a.Registry == nil {
		return reply{}, metadata.ErrUnavailable
	}
	app := r.PathValue("app")
	if r.Pattern == bundleImportPattern {
		return a.importBundle(ctx, q, r, u, access, app, evidence)
	}
	revision, err := strconv.ParseInt(r.PathValue("revision"), 10, 64)
	if err != nil || revision < 1 || revision > 1000000000 {
		return denied(400, "invalid_revision", "Invalid revision"), nil
	}
	version, source, err := a.Registry.GetSource(ctx, q, access, app, revision)
	if errors.Is(err, metadata.ErrNotFound) {
		return denied(404, "not_found", "Metadata version not found"), nil
	}
	if err != nil {
		return reply{}, err
	}
	metadataEvidence(ctx, evidence, version)
	if r.Pattern == bundleExportPattern {
		if refusal, err := checkExportContent(source.JSON()); refusal.status != 0 || err != nil {
			return refusal, err
		}
	}
	catalog := a.catalogFor(access)
	program, diagnostics := compiler.Compile(source, catalog)
	if !program.Valid() {
		issues := diagnosticIssues(diagnostics)
		if refusal, err := checkExportContent(issues); refusal.status != 0 || err != nil {
			return refusal, err
		}
		return reply{status: 422, code: "compile_failed", message: "The revision does not compile", issues: issues}, nil
	}
	evidence.State.IRHash = program.Hash()
	if r.Pattern == dictionaryPattern {
		d, err := portability.BuildDictionary(program)
		if err != nil {
			return reply{}, err
		}
		if refusal, err := checkExportContent(d); refusal.status != 0 || err != nil {
			return refusal, err
		}
		switch r.URL.Query().Get("format") {
		case "", "json":
			return reply{status: 200, body: d}, nil
		case "markdown":
			return reply{status: 200, raw: d.Markdown(), contentType: "text/markdown; charset=utf-8"}, nil
		}
		return denied(400, "invalid_format", "Use format=json or format=markdown"), nil
	}
	b, err := portability.Export(source, program, catalog.ToolCatalog, &portability.Provenance{ExportedAt: time.Now().UTC().Format(time.RFC3339), SourceRevision: revision})
	if err != nil {
		return reply{status: 422, code: "bundle_unexportable", message: "The revision cannot be exported as a bundle"}, nil
	}
	archive, err := b.Archive()
	if err != nil {
		return reply{status: 422, code: portability.CodeTooLarge, message: "The bundle exceeds the archive limit"}, nil
	}
	evidence.State.ArtifactHash = b.Hash()
	return reply{status: 200, body: bundleReply{BundleHash: b.Hash(), FormatVersion: portability.FormatVersion, Manifest: b.ManifestJSON(), Archive: base64.StdEncoding.EncodeToString(archive), ArchiveType: exportArchiveFormatName}}, nil
}

// importBundle verifies a pinned bundle, plans the import against this tenant's own catalog and
// appends the remapped source as a new draft revision. It calls nothing else that writes: no
// candidate, approval, activation or data change can follow from an import (ADR077 section 4).
func (a API) importBundle(ctx context.Context, q postgres.Executor, r *http.Request, u identity.User, access tenant.Access, app string, evidence *audit.Entry) (reply, error) {
	// Appending a draft is a metadata write: the importer needs it in addition to bundles.import.
	write := enforce(a.Policy.Decide(ctx, policy.Subject{User: u, Access: access}, "metadata.write", policy.Resource{TenantID: access.TenantID(), Type: "metadata", AppID: app}, policy.Context{RequestID: evidence.RequestID, TraceID: evidence.TraceID}))
	if !write.Allow {
		return denied(403, "forbidden", "Access is denied"), nil
	}
	body, ok := readImportRequest(r)
	if !ok {
		return denied(400, "invalid_import", "Import request is invalid"), nil
	}
	archive, err := base64.StdEncoding.Strict().DecodeString(body.Archive)
	if err != nil {
		return denied(400, "invalid_import", "Import request is invalid"), nil
	}
	refused := func(err error) (reply, error) {
		var refusal *portability.Refusal
		if !errors.As(err, &refusal) {
			return reply{}, err
		}
		evidence.State.RefusalCode = strings.ToUpper(refusal.Code)
		return reply{status: 422, code: refusal.Code, message: "The bundle cannot be imported", issues: diagnosticIssues(refusal.Diagnostics)}, nil
	}
	b, err := portability.Open(archive, body.BundleHash)
	if err != nil {
		return refused(err)
	}
	evidence.State.ArtifactHash = b.Hash()
	plan, err := portability.PlanImport(ctx, b, portability.Target{AppID: app, Namespace: body.Namespace, Catalog: a.catalogFor(access)})
	if err != nil {
		return refused(err)
	}
	evidence.State.IRHash = plan.Report.TargetIRHash
	v, err := a.Registry.Append(ctx, q, access, *body.ExpectedRevision, plan.Source)
	if errors.Is(err, metadata.ErrConflict) {
		return denied(409, "revision_conflict", "Reload the current revision before importing"), nil
	}
	if err != nil {
		return reply{}, err
	}
	metadataEvidence(ctx, evidence, v)
	return reply{status: 201, body: importReply{Report: plan.Report, Revision: v}}, nil
}

func readImportRequest(r *http.Request) (importRequest, bool) {
	var body importRequest
	typ, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || typ != "application/json" || r.Body == nil {
		return body, false
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, importRequestBytes+1))
	if err != nil || len(raw) > importRequestBytes {
		return body, false
	}
	// Duplicate or differently cased keys, invalid UTF-8 and trailing data are refused before the
	// typed decode, which then refuses unknown members.
	if _, err = metadata.DecodeArtifactJSON(raw, importRequestBytes, 1); err != nil {
		return body, false
	}
	// encoding/json matches member names case-insensitively; only the exact spellings are accepted.
	var members map[string]json.RawMessage
	if json.Unmarshal(raw, &members) != nil {
		return body, false
	}
	for name := range members {
		if name != "bundle_hash" && name != "archive" && name != "expected_revision" && name != "namespace" {
			return body, false
		}
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&body) != nil || d.More() {
		return body, false
	}
	if !portability.ValidHash(body.BundleHash) || body.Archive == "" || body.ExpectedRevision == nil || *body.ExpectedRevision < 0 || *body.ExpectedRevision >= 1000000000 {
		return body, false
	}
	return body, true
}

func diagnosticIssues(ds []compiler.Diagnostic) []metadata.Issue {
	issues := make([]metadata.Issue, 0, len(ds))
	for _, d := range ds {
		issues = append(issues, metadata.Issue{Path: d.Path, Code: d.Code, Message: d.Message})
	}
	return issues
}

// exportRecords answers one page of an entity as JSON Lines (portability.EncodeRecords). The page
// is read by QueryVisibleWithPolicy exactly like a query of every field of the entity: the data.*
// decisions, DataScope, field policy and forced RLS of the caller apply, and each decision is
// audited by the caller's check batch. Only "after" and "limit" are accepted.
func (a API) exportRecords(ctx context.Context, q postgres.Executor, r *http.Request, access tenant.Access, evidence *audit.Entry, scope data.Scope, guard data.Guard, resolve data.ScopeResolver) (reply, error) {
	entityID := r.PathValue("entity")
	evidence.State.EntityID = entityID
	entity, ok := scope.Program().Entity(entityID)
	if len(entityID) > 160 || !ok {
		evidence.State.EntityID = ""
		return denied(400, "invalid_entity", "Invalid entity selection"), nil
	}
	limit, after, ok := exportQuery(r.URL.Query())
	if !ok {
		return denied(400, "invalid_export", "Use only after and limit (1 to 100)"), nil
	}
	fields := make([]string, 0, len(entity.Fields))
	for _, f := range entity.Fields {
		fields = append(fields, f.ID)
	}
	if refusal, err := checkExportContent(fields); refusal.status != 0 || err != nil {
		return refusal, err
	}
	page, err := (data.Store{}).QueryVisibleWithPolicy(ctx, q, scope, access, entityID, data.Query{Projection: fields, Limit: limit, After: after}, a.Policy, guard, resolve)
	if err != nil {
		return previewDataReply(nil, err)
	}
	dictionaryHash, err := portability.DictionaryHash(scope.Program())
	if err != nil {
		return reply{}, err
	}
	records := make([]portability.ExportedRecord, 0, len(page.Records))
	for _, record := range page.Records {
		if refusal, err := checkExportContent(record.Values); refusal.status != 0 || err != nil {
			return refusal, err
		}
		records = append(records, portability.ExportedRecord{ID: record.ID, Version: record.Version, Values: record.Values})
	}
	raw, err := portability.EncodeRecords(portability.RecordsHeader{AppID: scope.AppID(), EntityID: entityID, Revision: scope.Revision(), DatasetID: scope.DatasetID(), Binding: scope.BindingVersion(),
		IRHash: scope.Hash(), DictionaryHash: dictionaryHash, Fields: fields, Next: page.Next}, records)
	if err != nil {
		return reply{}, err
	}
	evidence.State.ExportedRecords = int64(len(records))
	return reply{status: 200, raw: raw, contentType: "application/x-ndjson"}, nil
}

func exportQuery(values url.Values) (int, string, bool) {
	limit := portability.MaxRecordsPerPage
	for key, list := range values {
		if len(list) != 1 || key != "after" && key != "limit" {
			return 0, "", false
		}
	}
	if raw := values.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > portability.MaxRecordsPerPage || raw != strconv.Itoa(n) {
			return 0, "", false
		}
		limit = n
	}
	return limit, values.Get("after"), true
}
