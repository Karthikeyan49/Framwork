package metadata

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	contracts "github.com/Karthikeyan49/Framwork/contracts/jsonschema"
	"github.com/Karthikeyan49/Framwork/internal/tools"
	js "github.com/santhosh-tekuri/jsonschema/v6"
)

var ErrInvalid = errors.New("invalid metadata")

type Issue struct {
	Path    string `json:"path"`
	Code    string `json:"code"`
	Message string `json:"message"`
}
type Invalid struct {
	Issues []Issue `json:"issues"`
}

func (e *Invalid) Error() string               { return ErrInvalid.Error() }
func (e *Invalid) Unwrap() error               { return ErrInvalid }
func invalid(path, code, message string) error { return &Invalid{[]Issue{{path, code, message}}} }

// Source is minted only after schema and structural validation. Its bytes cannot
// be modified by consumers. Hash identifies source storage, never compiler IR.
type Source struct {
	document Document
	raw      []byte
	hash     string
}

func (s Source) AppID() string         { return s.document.AppID }
func (s Source) Namespace() string     { return s.document.Namespace }
func (s Source) Hash() string          { return s.hash }
func (s Source) JSON() json.RawMessage { return append(json.RawMessage(nil), s.raw...) }

type Validator struct {
	schema             *js.Schema
	rulesSchema        *js.Schema
	workflowSchema     *js.Schema
	approvalSchema     *js.Schema
	integritySchema    *js.Schema
	toolWorkflowSchema *js.Schema
	largeSchema        *js.Schema
}
type noLoader struct{}

func (noLoader) Load(string) (any, error) {
	return nil, errors.New("external schema loading is disabled")
}

// Only fixed, embedded schema graphs are shared. Request/source validation state
// belongs to each call; tenant metadata and authorization are never cached here.
var embeddedSchemas = sync.OnceValues(compileEmbeddedSchemas)

func NewValidator() (*Validator, error) {
	template, err := embeddedSchemas()
	if err != nil {
		return nil, err
	}
	copy := *template
	return &copy, nil
}

func compileEmbeddedSchemas() (*Validator, error) {
	compile := func(file, version string) (*js.Schema, error) {
		raw, e := contracts.Files.ReadFile(file)
		if e != nil {
			return nil, e
		}
		schema, e := js.UnmarshalJSON(bytes.NewReader(raw))
		if e != nil {
			return nil, e
		}
		c := js.NewCompiler()
		c.DefaultDraft(js.Draft2020)
		c.UseLoader(noLoader{})
		id := "urn:framework:metadata:" + version
		if e = c.AddResource(id, schema); e != nil {
			return nil, e
		}
		return c.Compile(id)
	}
	old, e := compile("application-v1.schema.json", SchemaVersion)
	if e != nil {
		return nil, e
	}
	next, e := compile("application-v1.1.schema.json", RuleSchemaVersion)
	if e != nil {
		return nil, e
	}
	workflows, e := compile("application-v1.2.schema.json", WorkflowSchemaVersion)
	if e != nil {
		return nil, e
	}
	approvals, e := compile("application-v1.3.schema.json", ApprovalSchemaVersion)
	if e != nil {
		return nil, e
	}
	integrity, e := compile("application-v1.4.schema.json", IntegritySchemaVersion)
	if e != nil {
		return nil, e
	}
	toolWorkflows, e := compile("application-v1.5.schema.json", ToolWorkflowSchemaVersion)
	if e != nil {
		return nil, e
	}
	large, e := compile("application-v1.6.schema.json", LargeApplicationSchemaVersion)
	if e != nil {
		return nil, e
	}
	return &Validator{old, next, workflows, approvals, integrity, toolWorkflows, large}, nil
}
func (v *Validator) Parse(raw []byte) (Source, error) {
	return v.parse(raw, MaxBytes, MaxLargeBytes+RequestEnvelopeBytes)
}

// Persisted JSONB text may contain whitespace added by PostgreSQL. The
// validated normalized source still obeys the canonical bound for its version.
func (v *Validator) parse(raw []byte, legacyInputLimit, largeInputLimit int) (Source, error) {
	if v == nil || v.schema == nil {
		return Source{}, ErrUnavailable
	}
	if len(raw) > largeInputLimit {
		return Source{}, invalid("", "size_limit", "Metadata exceeds 1 MiB")
	}
	var nodes int
	value, err := decodeJSONWithNodes(raw, largeInputLimit, maxLargeNodes, &nodes)
	large := isLargeDocument(value)
	if !large && len(raw) > legacyInputLimit {
		return Source{}, invalid("", "size_limit", "Metadata exceeds 256 KiB")
	}
	if err != nil {
		if len(raw) <= legacyInputLimit && nodes > maxNodes {
			return Source{}, invalid("", "complexity_limit", "JSON exceeds nesting or node limits")
		}
		return Source{}, err
	}
	if !large && nodes > maxNodes {
		return Source{}, invalid("", "complexity_limit", "JSON exceeds nesting or node limits")
	}
	active := v.schema
	if large {
		active = v.largeSchema
	}
	if envelope, ok := value.(map[string]any); ok && envelope["schema_version"] == RuleSchemaVersion {
		active = v.rulesSchema
	}
	if envelope, ok := value.(map[string]any); ok && envelope["schema_version"] == WorkflowSchemaVersion {
		active = v.workflowSchema
	}
	if envelope, ok := value.(map[string]any); ok && envelope["schema_version"] == ApprovalSchemaVersion {
		active = v.approvalSchema
	}
	if envelope, ok := value.(map[string]any); ok && envelope["schema_version"] == IntegritySchemaVersion {
		active = v.integritySchema
	}
	if envelope, ok := value.(map[string]any); ok && envelope["schema_version"] == ToolWorkflowSchemaVersion {
		active = v.toolWorkflowSchema
	}
	if active == nil {
		return Source{}, ErrUnavailable
	}
	if err = active.Validate(value); err != nil {
		var validation *js.ValidationError
		if errors.As(err, &validation) {
			return Source{}, invalid("/"+strings.Join(validation.InstanceLocation, "/"), "schema_violation", "Document violates its versioned metadata schema")
		}
		return Source{}, ErrInvalid
	}
	normalized, err := json.Marshal(value)
	if err != nil {
		return Source{}, ErrInvalid
	}
	var document Document
	if err = json.Unmarshal(normalized, &document); err != nil {
		return Source{}, ErrInvalid
	}
	seen := map[string]bool{}
	for i, d := range document.Definitions {
		path := fmt.Sprintf("/definitions/%d", i)
		if seen[d.ID] {
			return Source{}, invalid(path+"/id", "duplicate_id", "Definition IDs must be unique")
		}
		seen[d.ID] = true
		if d.Namespace != document.Namespace {
			return Source{}, invalid(path+"/namespace", "namespace_mismatch", "Definition namespace must match its envelope")
		}
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		return Source{}, ErrInvalid
	}
	// Ensure Go serialization preserves the published contract, including empty
	// required arrays/maps and numeric spellings normalized for JSONB persistence.
	roundTripLimit, roundTripNodes := MaxBytes+RequestEnvelopeBytes, maxNodes
	if large {
		if len(encoded) > MaxLargeBytes {
			return Source{}, invalid("", "size_limit", "Normalized metadata exceeds 1 MiB")
		}
		roundTripLimit, roundTripNodes = MaxLargeBytes, maxLargeNodes
	}
	roundTrip, err := decodeJSONWithNodes(encoded, roundTripLimit, roundTripNodes, nil)
	if err != nil || active.Validate(roundTrip) != nil {
		return Source{}, ErrInvalid
	}
	if !large && len(encoded) > MaxBytes {
		return Source{}, invalid("", "size_limit", "Normalized metadata exceeds 256 KiB")
	}
	digest := sha256.Sum256(encoded)
	return Source{document, encoded, hex.EncodeToString(digest[:])}, nil
}

// DecodeJSON rejects duplicate keys, invalid UTF-8, trailing data and excessive
// nesting before schema validation. Numbers are exact decimal values with at most
// 18 fractional digits and bounded exponents; no floating-point hash conversion.
// foldKey canonicalises a JSON object key the way encoding/json matches struct
// fields (Unicode simple folding): every rune becomes the smallest member of its
// folding orbit.
func foldKey(s string) string {
	var b strings.Builder
	for _, r := range s {
		smallest := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			if f < smallest {
				smallest = f
			}
		}
		b.WriteRune(smallest)
	}
	return b.String()
}

func sourceSchema(value any) string {
	object, _ := value.(map[string]any)
	version, _ := object["schema_version"].(string)
	return version
}

func isLargeDocument(value any) bool { return sourceSchema(value) == LargeApplicationSchemaVersion }

func DecodeJSON(raw []byte) (any, error) { return decodeJSON(raw, MaxBytes+RequestEnvelopeBytes) }

// DecodeArtifactJSON keeps the strict decoder for application-bearing envelopes,
// whose byte and node budgets exceed those of ordinary typed requests.
func DecodeArtifactJSON(raw []byte, maxBytes, documents int) (any, error) {
	return decodeJSONWithNodes(raw, maxBytes, documents*maxLargeNodes+256, nil)
}
func decodeJSON(raw []byte, maxBytes int) (any, error) {
	return decodeJSONWithNodes(raw, maxBytes, maxNodes, nil)
}

func decodeJSONWithNodes(raw []byte, maxBytes, nodeLimit int, count *int) (any, error) {
	// Bytes that are not UTF-8, and the escape of half of a surrogate pair that the other half does not complete, would be decoded as U+FFFD: two different texts, one
	// value (independent review of the follow-up, FU-05; the tool gateway, the catalog and the AI provider refuse both since TS-04 and TF-07).
	if len(raw) == 0 || len(raw) > maxBytes || !utf8.Valid(raw) || tools.HasLoneSurrogateEscape(raw) {
		return nil, invalid("", "invalid_json", "Invalid or oversized JSON")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	nodes := 0
	var read func(int) (any, error)
	read = func(depth int) (any, error) {
		nodes++
		if depth > 32 || nodes > nodeLimit {
			return nil, invalid("", "complexity_limit", "JSON exceeds nesting or node limits")
		}
		token, err := dec.Token()
		if err != nil {
			return nil, ErrInvalid
		}
		switch token := token.(type) {
		case json.Delim:
			if token == '{' {
				values := map[string]any{}
				foldedKeys := map[string]string{}
				for dec.More() {
					key, err := dec.Token()
					if err != nil {
						return nil, ErrInvalid
					}
					name, ok := key.(string)
					if !ok || strings.ContainsRune(name, 0) {
						return nil, ErrInvalid
					}
					if _, exists := values[name]; exists {
						return nil, invalid("", "duplicate_key", "Duplicate JSON keys are forbidden")
					}
					// encoding/json matches struct fields with Unicode simple folding, so
					// {"revision":1,"Revision":2} (or "revisioN" spelled with a folded rune)
					// would decode to the LAST spelling while any other JSON reader sees two
					// unrelated keys. Keys that fold to the same name are duplicates.
					folded := foldKey(name)
					if other, exists := foldedKeys[folded]; exists && other != name {
						return nil, invalid("", "duplicate_key", "JSON keys that differ only by case are forbidden")
					}
					foldedKeys[folded] = name
					value, err := read(depth + 1)
					if err != nil {
						return nil, err
					}
					values[name] = value
				}
				end, err := dec.Token()
				if err != nil || end != json.Delim('}') {
					return nil, ErrInvalid
				}
				return values, nil
			}
			if token == '[' {
				values := []any{}
				for dec.More() {
					value, err := read(depth + 1)
					if err != nil {
						return nil, err
					}
					values = append(values, value)
				}
				end, err := dec.Token()
				if err != nil || end != json.Delim(']') {
					return nil, ErrInvalid
				}
				return values, nil
			}
			return nil, ErrInvalid
		case string:
			if strings.ContainsRune(token, 0) {
				return nil, invalid("", "unsupported_character", "NUL is not supported in persisted metadata")
			}
			return token, nil
		case json.Number:
			spelling := token.String()
			if len(spelling) > 64 {
				return nil, ErrInvalid
			}
			if at := strings.IndexAny(spelling, "eE"); at >= 0 {
				exponent, err := strconv.Atoi(spelling[at+1:])
				if err != nil || exponent < -18 || exponent > 18 {
					return nil, invalid("", "number_limit", "Numeric exponent exceeds supported bounds")
				}
			}
			number, ok := new(big.Rat).SetString(spelling)
			if !ok {
				return nil, ErrInvalid
			}
			scaled := new(big.Rat).Mul(number, new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil)))
			if !scaled.IsInt() {
				return nil, invalid("", "number_limit", "Numbers support at most 18 decimal places")
			}
			if number.IsInt() {
				return json.Number(number.Num().String()), nil
			}
			canonical := strings.TrimRight(strings.TrimRight(number.FloatString(18), "0"), ".")
			return json.Number(canonical), nil
		default:
			return token, nil
		}
	}
	value, err := read(0)
	if count != nil {
		*count = nodes
	}
	if err != nil {
		return nil, err
	}
	if _, err = dec.Token(); err != io.EOF {
		return nil, invalid("", "trailing_json", "Exactly one JSON document is required")
	}
	return value, nil
}
