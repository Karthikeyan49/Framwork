package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/audit"
	"github.com/Karthikeyan49/Framwork/internal/metadata"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/runtime/rules"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
)

func hasRecordEffects(w metadata.Workflow) bool {
	if w.StartOn != "" {
		return true
	}
	for _, state := range w.States {
		if len(state.Outcomes) != 0 {
			return true
		}
	}
	return false
}

func validOutcomes(entity string, fields []rules.Field, outcomes map[string]metadata.ApprovalOutcome) bool {
	declared := make(map[string]rules.Field, len(fields))
	for _, f := range fields {
		declared[f.ID] = f
	}
	core := "field." + strings.TrimPrefix(entity, "entity.") + ".id"
	for decision, outcome := range outcomes {
		if (decision != "approved" && decision != "rejected") || len(outcome.Set) == 0 || len(outcome.Set) > 32 {
			return false
		}
		for id, assignment := range outcome.Set {
			f, ok := declared[id]
			if !ok || id == core {
				return false
			}
			switch assignment.Source {
			case "literal":
				value, err := metadata.DecodeJSON(assignment.Value)
				canonical, _ := json.Marshal(value)
				if err != nil || !bytes.Equal(canonical, assignment.Value) {
					return false
				}
				if _, err = metadata.NormalizeFieldValue(metadata.Field{Type: f.Type.Kind, Required: f.Required, Currency: f.Type.Currency, EnumValues: f.EnumValues}, value); err != nil {
					return false
				}
			case "approver":
				if f.Type.Kind != "string" || len(assignment.Value) != 0 {
					return false
				}
			case "decision_time":
				if f.Type.Kind != "datetime" || len(assignment.Value) != 0 {
					return false
				}
			default:
				return false
			}
		}
	}
	return true
}

// Approval-gated tools require the unmodified start record version in SQL.
// Check every possible downstream path after a decision that writes the record.
func outcomesRespectToolFence(ordered []State, states map[string]State) bool {
	var pending []string
	for _, state := range ordered {
		for _, tr := range state.Transitions {
			if _, writes := state.Outcomes[tr.On]; writes {
				pending = append(pending, tr.To)
			}
		}
	}
	seen := make(map[string]bool, len(states))
	for i := 0; i < len(pending); i++ {
		id := pending[i]
		if seen[id] {
			continue
		}
		seen[id] = true
		state := states[id]
		if state.IsTool() && state.ToolContract.Approval != "NONE" {
			return false
		}
		for _, tr := range state.Transitions {
			pending = append(pending, tr.To)
		}
	}
	return true
}

// WriteOutcome applies the resolved patch in the approval signal transaction.
// The platform uses the pinned scope and deciding member's data policy.
type WriteOutcome func(context.Context, postgres.Executor, tenant.Access, Pin, audit.Entry, map[string]any) error

// OutcomeFailure carries safe evidence for the API to audit after rollback.
type OutcomeFailure struct {
	Evidence audit.Entry
	Cause    error
}

func (e *OutcomeFailure) Error() string { return "workflow outcome failed" }
func (e *OutcomeFailure) Unwrap() error { return e.Cause }

func (s Store) applyOutcome(ctx context.Context, q postgres.Executor, a tenant.Access, x stored, entry audit.Entry, decision string, outcome metadata.ApprovalOutcome, now time.Time) error {
	if s.WriteOutcome == nil {
		return ErrInvalid
	}
	values := make(map[string]any, len(outcome.Set))
	for id, assignment := range outcome.Set {
		switch assignment.Source {
		case "literal":
			value, err := metadata.DecodeJSON(assignment.Value)
			if err != nil {
				return ErrInvalid
			}
			values[id] = value
		case "approver":
			values[id] = a.ActorID()
		case "decision_time":
			values[id] = now.UTC().Format(time.RFC3339Nano)
		default:
			return ErrInvalid
		}
	}
	// The decision uses the original snapshot. Only earlier outcomes committed
	// by this same instance can advance its expected record version.
	var prior int64
	err := q.QueryRowContext(ctx, `SELECT count(*) FROM runtime.workflow_history WHERE tenant_id=$1 AND instance_id=$2 AND sequence<=$3 AND event IN ('approve','reject') AND step_key<>''`, a.TenantID(), x.ID, x.Version).Scan(&prior)
	if err != nil {
		return err
	}
	entry = workflowEvidence(entry, x.Instance, "outcome", x.StateID+":"+decision)
	entry.State.RecordVersion = x.Pin.RecordVersion + prior
	return s.WriteOutcome(ctx, q, a, x.Pin, entry, values)
}
