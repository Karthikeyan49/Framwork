package workflow

import (
	"encoding/json"
	"testing"

	"github.com/Karthikeyan49/Framwork/internal/metadata"
)

func TestOutcomeBranchesPreserveApprovalGatedToolSnapshot(t *testing.T) {
	w := toolWorkflow()
	w.StartOn = "create"
	w.States = []metadata.WorkflowState{
		{ID: "state.start", Type: "start", Transitions: []metadata.Transition{{To: "state.review"}}},
		{ID: "state.review", Type: "approval", ApprovalRoles: []string{"admin"}, ApprovalTimeoutMS: 1000, Transitions: []metadata.Transition{{To: "state.delay", On: "approved"}, {To: "state.done", On: "rejected"}}},
		{ID: "state.delay", Type: "timer", TimerMS: 100, Transitions: []metadata.Transition{{To: "state.call"}}},
		{ID: "state.call", Type: "activity", Activity: toolActivity(), Transitions: []metadata.Transition{{To: "state.done"}}},
		{ID: "state.done", Type: "complete", Transitions: []metadata.Transition{}},
	}
	patch := metadata.ApprovalOutcome{Set: map[string]metadata.OutcomeValue{"field.item.note": {Source: "literal", Value: json.RawMessage(`"Reviewed"`)}}}
	for _, tc := range []struct {
		approval, patchedBranch string
		valid                   bool
	}{
		{"REQUIRED", "", true},
		{"REQUIRED", "rejected", true},
		{"NONE", "approved", true},
		{"REQUIRED", "approved", false},
	} {
		t.Run(tc.approval+"/"+tc.patchedBranch, func(t *testing.T) {
			w.States[1].Outcomes = nil
			if tc.patchedBranch != "" {
				w.States[1].Outcomes = map[string]metadata.ApprovalOutcome{tc.patchedBranch: patch}
			}
			resolver := func(ref, version string) (ToolResolution, bool) {
				tool, ok := itemResolver(testToolHash)(ref, version)
				tool.Contract.Approval = tc.approval
				return tool, ok
			}
			p, err := CompileDefinitionWithTools("workflow.item", w, itemFields(), nil, resolver)
			if (err == nil) != tc.valid || tc.valid && (!p.MatchesDefinition("workflow.item", w, itemFields()) || p.Plan().DSLVersion != RecordOutcomeDSLVersion) {
				t.Fatal(tc.valid, err)
			}
			if tc.approval == "REQUIRED" && tc.patchedBranch == "rejected" {
				plan := p.Plan()
				planState(&plan, "state.review").Outcomes["approved"] = patch
				if err := restorePlan(plan); err == nil {
					t.Fatal("restore admitted a path invalidated by its own record write")
				}
			}
		})
	}
}
