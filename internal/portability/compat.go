package portability

import (
	"slices"
	"strconv"
	"strings"

	"github.com/Karthikeyan49/Framwork/internal/compiler"
	"github.com/Karthikeyan49/Framwork/internal/metadata"
)

// Closed refusal codes. They are API error codes and audit refusal evidence; they never carry
// text from the bundle.
const (
	CodeArchiveInvalid      = "bundle_archive_invalid"
	CodeTooLarge            = "bundle_too_large"
	CodeManifestInvalid     = "bundle_manifest_invalid"
	CodeFormatUnsupported   = "bundle_format_unsupported"
	CodeSchemaUnsupported   = "bundle_schema_unsupported"
	CodeIRUnsupported       = "bundle_ir_unsupported"
	CodeHashMismatch        = "bundle_hash_mismatch"
	CodeTampered            = "bundle_tampered"
	CodeSourceInvalid       = "bundle_source_invalid"
	CodeIRInvalid           = "bundle_ir_invalid"
	CodeIRMismatch          = "bundle_ir_mismatch"
	CodeTargetInvalid       = "bundle_target_invalid"
	CodeToolMissing         = "bundle_tool_missing"
	CodeToolContractDiffers = "bundle_tool_contract_differs"
	CodeSecretMissing       = "bundle_secret_missing"
	CodeCompileFailed       = "bundle_compile_failed"
)

// Refusal is a closed-code refusal of a bundle. Diagnostics are set only for CodeCompileFailed and
// come from the target's own compiler.
type Refusal struct {
	Code        string
	Diagnostics []compiler.Diagnostic
}

func (r *Refusal) Error() string { return "bundle refused: " + r.Code }

func refuse(code string) error { return &Refusal{Code: code} }

// SupportedSchemaVersions are the authoring schema versions this build validates.
func SupportedSchemaVersions() []string {
	return []string{metadata.SchemaVersion, metadata.RuleSchemaVersion, metadata.WorkflowSchemaVersion, metadata.ApprovalSchemaVersion,
		metadata.IntegritySchemaVersion, metadata.ToolWorkflowSchemaVersion, metadata.LargeApplicationSchemaVersion}
}

// Compatible applies the compatibility rules of ADR077 section 2 and returns "" or a refusal code:
//
//   - the format name is Format, and the format version has this build's major version and a minor
//     version no higher than this build's (a patch version never changes the structure);
//   - the authoring schema version is one this build validates;
//   - the IR version is one this build restores (compiler.SupportedIRVersions).
//
// A newer framework therefore reads every older 1.x bundle; an older framework refuses a bundle
// with a newer minor version instead of ignoring members it does not know.
func Compatible(m Manifest) string {
	if m.Format != Format || !readableFormat(m.FormatVersion) {
		return CodeFormatUnsupported
	}
	if !slices.Contains(SupportedSchemaVersions(), m.Application.SchemaVersion) {
		return CodeSchemaUnsupported
	}
	if !slices.Contains(compiler.SupportedIRVersions(), m.Compiler.IRVersion) {
		return CodeIRUnsupported
	}
	return ""
}

func readableFormat(version string) bool {
	have, ok := semver(version)
	if !ok {
		return false
	}
	mine, _ := semver(FormatVersion)
	return have[0] == mine[0] && have[1] <= mine[1]
}

func semver(v string) ([3]int, bool) {
	var out [3]int
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || n > 9999 || p != strconv.Itoa(n) {
			return out, false
		}
		out[i] = n
	}
	return out, true
}
