// Package metadata owns validated authoring definitions and immutable source revisions.
package metadata

import (
	"encoding/json"
	"github.com/Karthikeyan49/Framwork/internal/erp"
)

const SchemaVersion = "1.0.0"
const RuleSchemaVersion = "1.1.0"
const WorkflowSchemaVersion = "1.2.0"
const ApprovalSchemaVersion = "1.3.0"
const IntegritySchemaVersion = "1.4.0"

// ToolWorkflowSchemaVersion is the opt-in ADR100 authoring contract: identical
// to IntegritySchemaVersion (which includes ApprovalSchemaVersion) except that
// an activity may reference a tool. 1.3.0 and 1.4.0 are the approval-role and
// integrity contracts and never admit a tool activity.
const ToolWorkflowSchemaVersion = "1.5.0"

// LargeApplicationSchemaVersion opts into the ADR064 authoring size limits.
const LargeApplicationSchemaVersion = "1.6.0"

// ToolSchema reports the authoring versions that admit tool activities.
func ToolSchema(v string) bool {
	return v == ToolWorkflowSchemaVersion || v == LargeApplicationSchemaVersion
}

// IntegritySchema reports the authoring versions that admit governed integrity
// claims (field.unique): 1.4.0 and its supersets.
func IntegritySchema(v string) bool {
	return v == IntegritySchemaVersion || ToolSchema(v)
}

// WorkflowSchema reports the authoring versions with rule/workflow V2 (DSL2)
// semantics: 1.2.0 and every later supported contract.
func WorkflowSchema(v string) bool {
	return v == WorkflowSchemaVersion || v == ApprovalSchemaVersion || IntegritySchema(v)
}

const (
	MaxBytes             = 256 << 10
	MaxLargeBytes        = 1 << 20
	RequestEnvelopeBytes = 4096
	maxNodes             = 16000
	maxLargeNodes        = 64000
	maxStoredBytes       = 300000
	maxLargeStoredBytes  = 1280 << 10
)

type Document struct {
	SchemaVersion string       `json:"schema_version"`
	AppID         string       `json:"app_id"`
	Namespace     string       `json:"namespace"`
	BaseVersion   *string      `json:"base_version"`
	Definitions   []Definition `json:"definitions"`
}
type Definition struct {
	ID            string        `json:"id"`
	SchemaVersion string        `json:"schema_version"`
	Namespace     string        `json:"namespace"`
	Label         string        `json:"label"`
	Kind          string        `json:"kind"`
	Entity        *Entity       `json:"entity,omitempty"`
	Field         *Field        `json:"field,omitempty"`
	Relationship  *Relationship `json:"relationship,omitempty"`
	Page          *Page         `json:"page,omitempty"`
	Rule          *Rule         `json:"rule,omitempty"`
	Workflow      *Workflow     `json:"workflow,omitempty"`
	Tool          *Tool         `json:"tool,omitempty"`
}
type Entity struct {
	Fields []string          `json:"fields"`
	Unique []CompositeUnique `json:"unique,omitempty"`
}

type CompositeUnique struct {
	ID     string   `json:"id"`
	Fields []string `json:"fields"`
}
type Field struct {
	EntityRef   string   `json:"entity_ref"`
	Type        string   `json:"type"`
	Required    bool     `json:"required"`
	EnumValues  []string `json:"enum_values,omitempty"`
	Currency    string   `json:"currency,omitempty"`
	ReferenceTo string   `json:"reference_to,omitempty"`
	Unique      bool     `json:"unique,omitempty"`
	// Numbering and FX are ADR074 system-assigned posting behaviours (schema 1.6.0
	// only). Omission keeps the original bytes of every existing document.
	Numbering *Numbering `json:"numbering,omitempty"`
	FX        *FXCapture `json:"fx,omitempty"`
}

// Posting triggers of a system-assigned field: the record create command or the
// later post command.
const (
	PostOnCreate = "create"
	PostOnPost   = "post"
)

// Numbering assigns a gapless final number from a tenant number series.
type Numbering struct {
	Series    string `json:"series"`
	On        string `json:"on"`
	DateField string `json:"date_field,omitempty"`
}

// FXCapture stores the effective tenant FX rate (source currency field to the
// target currency) and persists its snapshot with the posted record.
type FXCapture struct {
	SourceCurrencyField string `json:"source_currency_field"`
	TargetCurrency      string `json:"target_currency"`
	On                  string `json:"on"`
	DateField           string `json:"date_field,omitempty"`
}
type Relationship struct {
	FromEntity  string `json:"from_entity"`
	ToEntity    string `json:"to_entity"`
	FromField   string `json:"from_field"`
	ToField     string `json:"to_field"`
	Cardinality string `json:"cardinality"`
}
type Page struct {
	EntityRef  string      `json:"entity_ref"`
	Components []Component `json:"components"`
}
type Component struct {
	Type      string      `json:"type"`
	Label     string      `json:"label,omitempty"`
	FieldRef  string      `json:"field_ref,omitempty"`
	EntityRef string      `json:"entity_ref,omitempty"`
	Children  []Component `json:"children,omitempty"`
}
type Expression struct {
	Op        string          `json:"op"`
	Value     json.RawMessage `json:"value,omitempty"`
	FieldRef  string          `json:"field_ref,omitempty"`
	Args      []Expression    `json:"args,omitempty"`
	ValueType string          `json:"value_type,omitempty"`
}
type Rule struct {
	EntityRef  string                 `json:"entity_ref"`
	ResultType string                 `json:"result_type"`
	Expression Expression             `json:"expression"`
	DSLVersion string                 `json:"dsl_version,omitempty"`
	Calendars  []erp.BusinessCalendar `json:"calendars,omitempty"`
}
type Retry struct {
	MaxAttempts      int `json:"max_attempts"`
	InitialBackoffMS int `json:"initial_backoff_ms"`
	MaxBackoffMS     int `json:"max_backoff_ms"`
}

// Activity is a local or (schema 1.5.0 and later) tool activity. Every published schema
// requires timeout_ms >= 1 for local/legacy activities, so omitting the zero
// value never changes the bytes of an existing valid document or plan;
// tool activities have no timeout (the trusted catalog bounds it). Inputs maps
// a tool input name to a field of the workflow entity.
type Activity struct {
	ToolRef              string            `json:"tool_ref,omitempty"`
	LocalRef             string            `json:"local_ref,omitempty"`
	Version              string            `json:"version,omitempty"`
	Inputs               map[string]string `json:"inputs,omitempty"`
	TimeoutMS            int               `json:"timeout_ms,omitempty"`
	Retry                Retry             `json:"retry"`
	CompensationToolRef  string            `json:"compensation_tool_ref,omitempty"`
	CompensationLocalRef string            `json:"compensation_local_ref,omitempty"`
}
type Transition struct {
	To        string      `json:"to"`
	On        string      `json:"on,omitempty"`
	Condition *Expression `json:"condition,omitempty"`
}
type WorkflowState struct {
	ID                string                     `json:"id"`
	Type              string                     `json:"type"`
	Transitions       []Transition               `json:"transitions"`
	Activity          *Activity                  `json:"activity,omitempty"`
	ApprovalRoles     []string                   `json:"approval_roles,omitempty"`
	TimerMS           int                        `json:"timer_ms,omitempty"`
	ApprovalTimeoutMS int                        `json:"approval_timeout_ms,omitempty"`
	Outcomes          map[string]ApprovalOutcome `json:"outcomes,omitempty"`
}

// ApprovalOutcome assigns typed values to fields of the workflow's own record.
type ApprovalOutcome struct {
	Set map[string]OutcomeValue `json:"set"`
}

type OutcomeValue struct {
	Source string          `json:"source"`
	Value  json.RawMessage `json:"value,omitempty"`
}

type Workflow struct {
	DSLVersion   string          `json:"dsl_version,omitempty"`
	Version      string          `json:"version,omitempty"`
	TimeoutMS    int             `json:"timeout_ms,omitempty"`
	EntityRef    string          `json:"entity_ref"`
	Trigger      string          `json:"trigger"`
	InitialState string          `json:"initial_state"`
	States       []WorkflowState `json:"states"`
	StartOn      string          `json:"start_on,omitempty"`
}

// ValueSchema is a bounded local JSON Schema subset for future tool payloads.
// It has no remote reference, arbitrary keyword, default credential or executable value.
type ValueSchema struct {
	Type                 string                  `json:"type"`
	Properties           *map[string]ValueSchema `json:"properties,omitempty"`
	Required             *[]string               `json:"required,omitempty"`
	AdditionalProperties *bool                   `json:"additionalProperties,omitempty"`
	Items                *ValueSchema            `json:"items,omitempty"`
	MaxLength            *int                    `json:"maxLength,omitempty"`
	MaxItems             *int                    `json:"maxItems,omitempty"`
}
type Tool struct {
	InputSchema  ValueSchema `json:"input_schema"`
	OutputSchema ValueSchema `json:"output_schema"`
	Permissions  []string    `json:"permissions"`
	SideEffect   string      `json:"side_effect"`
	SandboxMode  string      `json:"sandbox_mode"`
	Approval     string      `json:"approval"`
	TimeoutMS    int         `json:"timeout_ms"`
	Retry        Retry       `json:"retry"`
	Audit        string      `json:"audit"`
	TenantScope  string      `json:"tenant_scope"`
}
