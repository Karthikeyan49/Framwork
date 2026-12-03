package portability

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/Karthikeyan49/Framwork/internal/compiler"
	"github.com/Karthikeyan49/Framwork/internal/metadata"
	"github.com/Karthikeyan49/Framwork/internal/runtime/workflow"
)

// DictionaryFormat identifies the data dictionary contract (ADR077 section 3). A change to its
// members or to the Markdown layout is a new format, never an edit of this one.
const DictionaryFormat = "data-dictionary-v1"

// AccessSummary is the fixed statement of how access to the data described by a dictionary is
// decided. Role grants are tenant configuration, not part of an application, so a dictionary never
// lists them; it says where they come from.
const AccessSummary = "Default deny. A tenant role must grant data.entity, data.field and data.row actions; " +
	"DataScope row predicates, field policy and forced row-level security apply to every read and write. " +
	"Role grants are tenant configuration and are not part of the application."

// Dictionary is generated from compiled IR only: it never reads tenant data or tenant roles.
type Dictionary struct {
	Format        string             `json:"format"`
	Application   DictionaryApp      `json:"application"`
	Entities      []DictionaryEntity `json:"entities"`
	Relationships []DictionaryLink   `json:"relationships"`
	Policies      DictionaryPolicies `json:"policies"`
}
type DictionaryApp struct {
	AppID         string `json:"app_id"`
	Namespace     string `json:"namespace"`
	SchemaVersion string `json:"schema_version"`
	IRVersion     string `json:"ir_version"`
	IRHash        string `json:"ir_hash"`
}
type DictionaryEntity struct {
	ID     string              `json:"id"`
	Label  string              `json:"label"`
	Fields []DictionaryField   `json:"fields"`
	Unique []DictionaryUnique  `json:"composite_unique"`
	Rules  []string            `json:"rules"`
	Flows  []string            `json:"workflows"`
	Refs   []DictionaryRefFrom `json:"referenced_by"`
}
type DictionaryField struct {
	ID          string   `json:"id"`
	Label       string   `json:"label"`
	Type        string   `json:"type"`
	Required    bool     `json:"required"`
	CoreID      bool     `json:"core_id"`
	Unique      bool     `json:"unique"`
	EnumValues  []string `json:"enum_values,omitempty"`
	Currency    string   `json:"currency,omitempty"`
	ReferenceTo string   `json:"reference_to,omitempty"`
}
type DictionaryUnique struct {
	ID     string   `json:"id"`
	Fields []string `json:"fields"`
}
type DictionaryRefFrom struct {
	EntityID string `json:"entity_id"`
	FieldID  string `json:"field_id"`
}
type DictionaryLink struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	FromEntity  string `json:"from_entity"`
	FromField   string `json:"from_field"`
	ToEntity    string `json:"to_entity"`
	ToField     string `json:"to_field"`
	Cardinality string `json:"cardinality"`
}
type DictionaryPolicies struct {
	Access    string               `json:"access"`
	Rules     []DictionaryRule     `json:"rules"`
	Workflows []DictionaryWorkflow `json:"workflows"`
}
type DictionaryRule struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	EntityID   string `json:"entity_id"`
	ResultType string `json:"result_type"`
}
type DictionaryWorkflow struct {
	ID              string               `json:"id"`
	Label           string               `json:"label"`
	EntityID        string               `json:"entity_id"`
	Trigger         string               `json:"trigger"`
	StartOn         string               `json:"start_on,omitempty"`
	ApprovalStates  []DictionaryApproval `json:"approval_states"`
	Tools           []DictionaryTool     `json:"tools"`
	LocalActivities []string             `json:"local_activities"`
}
type DictionaryApproval struct {
	State string   `json:"state"`
	Roles []string `json:"roles"`
}
type DictionaryTool struct {
	State      string `json:"state"`
	Ref        string `json:"ref"`
	Version    string `json:"version"`
	SideEffect string `json:"side_effect,omitempty"`
	Approval   string `json:"approval,omitempty"`
}

// BuildDictionary derives the dictionary of a valid program. Entities, relationships, rules and
// workflows are sorted by id; fields keep their compiled order; every list is present (empty, not
// null), so the JSON form is canonical.
func BuildDictionary(p compiler.Program) (Dictionary, error) {
	if !p.Valid() {
		return Dictionary{}, errInvalidProgram
	}
	ir := p.IR()
	doc := ir.Application
	d := Dictionary{Format: DictionaryFormat, Application: DictionaryApp{AppID: doc.AppID, Namespace: doc.Namespace, SchemaVersion: doc.SchemaVersion, IRVersion: ir.IRVersion, IRHash: p.Hash()},
		Entities: []DictionaryEntity{}, Relationships: []DictionaryLink{}, Policies: DictionaryPolicies{Access: AccessSummary, Rules: []DictionaryRule{}, Workflows: []DictionaryWorkflow{}}}
	index := map[string]int{}
	entities := append([]compiler.Entity(nil), ir.Entities...)
	sort.Slice(entities, func(i, j int) bool { return entities[i].ID < entities[j].ID })
	for _, e := range entities {
		entry := DictionaryEntity{ID: e.ID, Label: e.Label, Fields: []DictionaryField{}, Unique: []DictionaryUnique{}, Rules: []string{}, Flows: []string{}, Refs: []DictionaryRefFrom{}}
		for _, f := range e.Fields {
			entry.Fields = append(entry.Fields, DictionaryField{ID: f.ID, Label: f.Label, Type: f.Type, Required: f.Required, CoreID: f.CoreID, Unique: f.Unique, EnumValues: append([]string(nil), f.EnumValues...), Currency: f.Currency, ReferenceTo: f.ReferenceTo})
		}
		for _, u := range e.Unique {
			entry.Unique = append(entry.Unique, DictionaryUnique{ID: u.ID, Fields: append([]string{}, u.Fields...)})
		}
		sort.Slice(entry.Unique, func(i, j int) bool { return entry.Unique[i].ID < entry.Unique[j].ID })
		index[e.ID] = len(d.Entities)
		d.Entities = append(d.Entities, entry)
	}
	for _, e := range entities {
		for _, f := range e.Fields {
			if i, ok := index[f.ReferenceTo]; ok && f.Type == "reference" {
				d.Entities[i].Refs = append(d.Entities[i].Refs, DictionaryRefFrom{EntityID: e.ID, FieldID: f.ID})
			}
		}
	}
	for i := range d.Entities {
		refs := d.Entities[i].Refs
		sort.Slice(refs, func(a, b int) bool {
			return refs[a].EntityID < refs[b].EntityID || refs[a].EntityID == refs[b].EntityID && refs[a].FieldID < refs[b].FieldID
		})
	}
	plans := map[string]workflow.Plan{}
	for _, plan := range ir.Workflows {
		plans[plan.ID] = plan
	}
	definitions := append([]metadata.Definition(nil), doc.Definitions...)
	sort.Slice(definitions, func(i, j int) bool { return definitions[i].ID < definitions[j].ID })
	for _, def := range definitions {
		switch {
		case def.Relationship != nil:
			r := def.Relationship
			d.Relationships = append(d.Relationships, DictionaryLink{ID: def.ID, Label: def.Label, FromEntity: r.FromEntity, FromField: r.FromField, ToEntity: r.ToEntity, ToField: r.ToField, Cardinality: r.Cardinality})
		case def.Rule != nil:
			d.Policies.Rules = append(d.Policies.Rules, DictionaryRule{ID: def.ID, Label: def.Label, EntityID: def.Rule.EntityRef, ResultType: def.Rule.ResultType})
			if i, ok := index[def.Rule.EntityRef]; ok {
				d.Entities[i].Rules = append(d.Entities[i].Rules, def.ID)
			}
		case def.Workflow != nil:
			d.Policies.Workflows = append(d.Policies.Workflows, dictionaryWorkflow(def, plans[def.ID]))
			if i, ok := index[def.Workflow.EntityRef]; ok {
				d.Entities[i].Flows = append(d.Entities[i].Flows, def.ID)
			}
		}
	}
	return d, nil
}

func dictionaryWorkflow(def metadata.Definition, plan workflow.Plan) DictionaryWorkflow {
	w := def.Workflow
	out := DictionaryWorkflow{ID: def.ID, Label: def.Label, EntityID: w.EntityRef, Trigger: w.Trigger, StartOn: w.StartOn, ApprovalStates: []DictionaryApproval{}, Tools: []DictionaryTool{}, LocalActivities: []string{}}
	contracts := map[string]*workflow.ToolContract{}
	for _, s := range plan.States {
		contracts[s.ID] = s.ToolContract
	}
	states := append([]metadata.WorkflowState(nil), w.States...)
	sort.Slice(states, func(i, j int) bool { return states[i].ID < states[j].ID })
	locals := map[string]bool{}
	for _, s := range states {
		if s.Type == "approval" {
			roles := append([]string{}, s.ApprovalRoles...)
			sort.Strings(roles)
			out.ApprovalStates = append(out.ApprovalStates, DictionaryApproval{State: s.ID, Roles: roles})
		}
		if s.Activity == nil {
			continue
		}
		if s.Activity.ToolRef != "" {
			tool := DictionaryTool{State: s.ID, Ref: s.Activity.ToolRef, Version: s.Activity.Version}
			if c := contracts[s.ID]; c != nil {
				tool.SideEffect, tool.Approval = c.SideEffect, c.Approval
			}
			out.Tools = append(out.Tools, tool)
		}
		if s.Activity.LocalRef != "" && !locals[s.Activity.LocalRef] {
			locals[s.Activity.LocalRef] = true
			out.LocalActivities = append(out.LocalActivities, s.Activity.LocalRef)
		}
	}
	sort.Strings(out.LocalActivities)
	return out
}

// JSON is the canonical encoding (no indentation, Go field order, trailing newline).
func (d Dictionary) JSON() ([]byte, error) {
	raw, err := json.Marshal(d)
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

// Markdown renders the dictionary for people. Every authored label is escaped, so a label can
// neither break the table nor inject markup, links or HTML.
func (d Dictionary) Markdown() []byte {
	var b bytes.Buffer
	a := d.Application
	fmt.Fprintf(&b, "# Data dictionary: `%s`\n\n", a.AppID)
	fmt.Fprintf(&b, "- Format: `%s`\n- Namespace: `%s`\n- Schema version: `%s`\n- IR version: `%s`\n- IR hash: `%s`\n\n", d.Format, a.Namespace, a.SchemaVersion, a.IRVersion, a.IRHash)
	b.WriteString("## Entities\n\n")
	if len(d.Entities) == 0 {
		b.WriteString("None.\n\n")
	}
	for _, e := range d.Entities {
		fmt.Fprintf(&b, "### %s (`%s`)\n\n", escapeMarkdown(e.Label), e.ID)
		b.WriteString("| Field | Label | Type | Required | Unique | Details |\n|---|---|---|---|---|---|\n")
		for _, f := range e.Fields {
			fmt.Fprintf(&b, "| `%s` | %s | %s | %s | %s | %s |\n", f.ID, escapeMarkdown(f.Label), f.Type, yesNo(f.Required), yesNo(f.Unique), fieldDetails(f))
		}
		b.WriteString("\n")
		if len(e.Unique) > 0 {
			b.WriteString("Composite unique constraints:\n\n")
			for _, u := range e.Unique {
				fmt.Fprintf(&b, "- `%s`: %s\n", u.ID, codeList(u.Fields))
			}
			b.WriteString("\n")
		}
		if len(e.Refs) > 0 {
			refs := []string{}
			for _, r := range e.Refs {
				refs = append(refs, "`"+r.FieldID+"`")
			}
			fmt.Fprintf(&b, "Referenced by: %s\n\n", strings.Join(refs, ", "))
		}
		if len(e.Rules) > 0 {
			fmt.Fprintf(&b, "Rules: %s\n\n", codeList(e.Rules))
		}
		if len(e.Flows) > 0 {
			fmt.Fprintf(&b, "Workflows: %s\n\n", codeList(e.Flows))
		}
	}
	b.WriteString("## Relationships\n\n")
	if len(d.Relationships) == 0 {
		b.WriteString("None.\n\n")
	} else {
		b.WriteString("| Relationship | Label | From | To | Cardinality |\n|---|---|---|---|---|\n")
		for _, r := range d.Relationships {
			fmt.Fprintf(&b, "| `%s` | %s | `%s` | `%s` | %s |\n", r.ID, escapeMarkdown(r.Label), r.FromField, r.ToField, r.Cardinality)
		}
		b.WriteString("\n")
	}
	b.WriteString("## Policies summary\n\n")
	b.WriteString(d.Policies.Access + "\n\n")
	b.WriteString("### Rules\n\n")
	if len(d.Policies.Rules) == 0 {
		b.WriteString("None.\n\n")
	} else {
		b.WriteString("| Rule | Label | Entity | Result |\n|---|---|---|---|\n")
		for _, r := range d.Policies.Rules {
			fmt.Fprintf(&b, "| `%s` | %s | `%s` | %s |\n", r.ID, escapeMarkdown(r.Label), r.EntityID, r.ResultType)
		}
		b.WriteString("\n")
	}
	b.WriteString("### Workflows\n\n")
	if len(d.Policies.Workflows) == 0 {
		b.WriteString("None.\n")
	}
	for i, w := range d.Policies.Workflows {
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "#### %s (`%s`)\n\n", escapeMarkdown(w.Label), w.ID)
		fmt.Fprintf(&b, "- Entity: `%s`\n- Trigger: %s\n", w.EntityID, w.Trigger)
		if w.StartOn != "" {
			fmt.Fprintf(&b, "- Starts on: %s\n", w.StartOn)
		}
		for _, s := range w.ApprovalStates {
			roles := "none"
			if len(s.Roles) > 0 {
				roles = codeList(s.Roles)
			}
			fmt.Fprintf(&b, "- Approval `%s`: roles %s\n", s.State, roles)
		}
		for _, t := range w.Tools {
			contract := ""
			if t.SideEffect != "" {
				contract = fmt.Sprintf(" (side effect %s, approval %s)", t.SideEffect, t.Approval)
			}
			fmt.Fprintf(&b, "- Tool `%s`: `%s@%s`%s\n", t.State, t.Ref, t.Version, contract)
		}
		if len(w.LocalActivities) > 0 {
			fmt.Fprintf(&b, "- Local activities: %s\n", codeList(w.LocalActivities))
		}
	}
	return b.Bytes()
}

func yesNo(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}

func codeList(ids []string) string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = "`" + id + "`"
	}
	return strings.Join(out, ", ")
}

func fieldDetails(f DictionaryField) string {
	parts := []string{}
	if f.CoreID {
		parts = append(parts, "record identifier")
	}
	if len(f.EnumValues) > 0 {
		values := make([]string, len(f.EnumValues))
		for i, v := range f.EnumValues {
			values[i] = escapeMarkdown(v)
		}
		parts = append(parts, "values: "+strings.Join(values, ", "))
	}
	if f.Currency != "" {
		parts = append(parts, "currency "+f.Currency)
	}
	if f.ReferenceTo != "" {
		parts = append(parts, "references `"+f.ReferenceTo+"`")
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "; ")
}

// escapeMarkdown makes an authored string inert in a table cell: line breaks become spaces and
// every character with Markdown or HTML meaning is backslash escaped.
func escapeMarkdown(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '\r', '\n', '\t':
			b.WriteByte(' ')
		case '\\', '`', '*', '_', '{', '}', '[', ']', '(', ')', '#', '+', '-', '.', '!', '|', '<', '>', '&', '~':
			b.WriteByte('\\')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// DictionaryHash is the SHA-256 of the canonical dictionary JSON of a program: the value a bundle
// manifest records and every record export page carries.
func DictionaryHash(p compiler.Program) (string, error) {
	d, err := BuildDictionary(p)
	if err != nil {
		return "", err
	}
	raw, err := d.JSON()
	if err != nil {
		return "", err
	}
	return digest(raw), nil
}
