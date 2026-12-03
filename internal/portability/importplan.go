package portability

import (
	"context"
	"encoding/json"
	"regexp"

	"github.com/Karthikeyan49/Framwork/internal/compiler"
	"github.com/Karthikeyan49/Framwork/internal/metadata"
	"github.com/Karthikeyan49/Framwork/internal/runtime/workflow"
)

// SecretPresence reports whether a secret reference resolves in the deployment that will run the
// application. It is optional: the API process holds no tool secrets (the worker does), so only an
// operator check (cmd/bundle verify -secrets-dir) supplies it. It must never return a value.
type SecretPresence interface {
	Has(ctx context.Context, ref string) bool
}

// Target is where a bundle is imported: the tenant's own compile catalog (compiler.Catalog with
// Tenant set, so another tenant's private tool is reported exactly like a missing one), the target
// application id (the route's), and an optional namespace.
type Target struct {
	AppID     string
	Namespace string
	Catalog   compiler.Catalog
	Secrets   SecretPresence
}

// ImportPlan is the result of planning an import: a validated draft source and a report. It holds no
// program, candidate or release; the only thing a caller can do with it is append Source as a new
// draft revision.
type ImportPlan struct {
	Source metadata.Source
	Report ImportReport
}

// ImportReport is returned to the importer and summarised in audit. Hashes and identifiers only.
type ImportReport struct {
	Status             string        `json:"status"` // always "draft"
	BundleHash         string        `json:"bundle_hash"`
	FormatVersion      string        `json:"format_version"`
	SourceAppID        string        `json:"source_app_id"`
	SourceNamespace    string        `json:"source_namespace"`
	AppID              string        `json:"app_id"`
	Namespace          string        `json:"namespace"`
	Remapped           bool          `json:"remapped"`
	BundleSourceHash   string        `json:"bundle_source_hash"`
	ImportedSourceHash string        `json:"imported_source_hash"`
	BundleIRHash       string        `json:"bundle_ir_hash"`
	TargetIRHash       string        `json:"target_ir_hash"`
	IRReproduced       bool          `json:"ir_reproduced"`
	Tools              []ToolBinding `json:"tools"`
	ApprovalRoles      []string      `json:"approval_roles"`
	SecretsChecked     bool          `json:"secrets_checked"`
}

// ToolBinding says which target definition a bundle's tool dependency binds to.
type ToolBinding struct {
	Ref        string `json:"ref"`
	Version    string `json:"version"`
	BundleHash string `json:"bundle_hash"`
	TargetHash string `json:"target_hash"`
	SameHash   bool   `json:"same_hash"`
}

var appIDPattern = regexp.MustCompile(`^app\.[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`)

// PlanImport applies the id remapping rules and the dependency checks of ADR077 section 4 and
// compiles the remapped source with the target's own catalog:
//
//  1. app_id becomes the target's; namespace becomes Target.Namespace when set (on the envelope and
//     on every definition, which must match it). Definition ids are application-local and are never
//     remapped; nothing in a bundle names a tenant, actor, record or secret value.
//  2. Every tool dependency must exist in the target's tenant view at the same ref@version and pin
//     the same database-enforced contract (side effect, approval, idempotency, retry, replay window,
//     settle interval, timeout); a different definition hash alone is allowed (hosts, allowlists and
//     secret names are deployment configuration) and reported.
//  3. A dependency that sent a credential must send one in the target too; with Target.Secrets the
//     target's secret references must also resolve.
//  4. The remapped source must compile with the target catalog. The bundle's IR is never executed or
//     stored: the draft is compiled again by the normal path.
func PlanImport(ctx context.Context, b Bundle, t Target) (ImportPlan, error) {
	if b.hash == "" || !b.program.Valid() {
		return ImportPlan{}, refuse(CodeTampered)
	}
	if len(t.AppID) > 160 || !appIDPattern.MatchString(t.AppID) || t.Namespace != "" && (len(t.Namespace) > 100 || !namespacePattern.MatchString(t.Namespace)) {
		return ImportPlan{}, refuse(CodeTargetInvalid)
	}
	m := b.manifest
	var doc metadata.Document
	if err := json.Unmarshal(b.source.JSON(), &doc); err != nil {
		return ImportPlan{}, refuse(CodeSourceInvalid)
	}
	doc.AppID = t.AppID
	if t.Namespace != "" {
		doc.Namespace = t.Namespace
		for i := range doc.Definitions {
			doc.Definitions[i].Namespace = t.Namespace
		}
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return ImportPlan{}, refuse(CodeSourceInvalid)
	}
	validator, err := metadata.NewValidator()
	if err != nil {
		return ImportPlan{}, err
	}
	source, err := validator.Parse(raw)
	if err != nil {
		return ImportPlan{}, refuse(CodeTargetInvalid)
	}
	report := ImportReport{Status: "draft", BundleHash: b.hash, FormatVersion: m.FormatVersion, SourceAppID: m.Application.AppID, SourceNamespace: m.Application.Namespace,
		AppID: source.AppID(), Namespace: source.Namespace(), Remapped: source.AppID() != m.Application.AppID || source.Namespace() != m.Application.Namespace,
		BundleSourceHash: m.Application.SourceHash, ImportedSourceHash: source.Hash(), BundleIRHash: m.Compiler.IRHash,
		Tools: []ToolBinding{}, ApprovalRoles: append([]string{}, m.Dependencies.ApprovalRoles...), SecretsChecked: t.Secrets != nil}
	for _, dep := range m.Dependencies.Tools {
		def, ok := t.Catalog.ToolCatalog.Current(dep.Ref, dep.Version)
		if !ok || t.Catalog.Tenant != "" && !def.AllowsTenant(t.Catalog.Tenant) {
			return ImportPlan{}, refuse(CodeToolMissing)
		}
		if workflow.ToolContractOf(def) != dep.Contract {
			return ImportPlan{}, refuse(CodeToolContractDiffers)
		}
		if dep.Credential && def.Connector.SecretRef == "" || dep.SandboxCredential && (def.Sandbox.Endpoint == nil || def.Sandbox.Endpoint.SecretRef == "") {
			return ImportPlan{}, refuse(CodeSecretMissing)
		}
		if t.Secrets != nil {
			refs := []string{def.Connector.SecretRef}
			if def.Sandbox.Endpoint != nil {
				refs = append(refs, def.Sandbox.Endpoint.SecretRef)
			}
			for _, ref := range refs {
				if ref != "" && !t.Secrets.Has(ctx, ref) {
					return ImportPlan{}, refuse(CodeSecretMissing)
				}
			}
		}
		targetHash := def.Hash()
		report.Tools = append(report.Tools, ToolBinding{Ref: dep.Ref, Version: dep.Version, BundleHash: dep.PinnedHash, TargetHash: targetHash, SameHash: targetHash == dep.PinnedHash})
	}
	program, diagnostics := compiler.Compile(source, t.Catalog)
	if !program.Valid() {
		return ImportPlan{}, &Refusal{Code: CodeCompileFailed, Diagnostics: diagnostics}
	}
	report.TargetIRHash = program.Hash()
	report.IRReproduced = program.Hash() == m.Compiler.IRHash
	return ImportPlan{Source: source, Report: report}, nil
}

var namespacePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`)
