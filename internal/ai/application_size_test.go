package ai

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/Karthikeyan49/Framwork/internal/metadata"
)

func TestR009ProposalAndContextBudgets(t *testing.T) {
	const patch = `{"version":"ai-patch-proposal-v1","operations":[{"op":"add","target":"entity.probe","definition":{"id":"entity.probe","schema_version":"1.6.0","namespace":"example.probe","label":"Probe","kind":"entity","entity":{"fields":[]}},"rationale":"Test"}],"assumptions":[],"proposed_tests":[],"unresolved_requirements":[],"risk_flags":[]}`
	pad := func(s string, size int) []byte {
		return []byte(s[:len(s)-1] + strings.Repeat(" ", size-len(s)) + "}")
	}
	if _, err := ParsePatchProposal(pad(patch, maxLargeOutputBytes)); err != nil {
		t.Fatalf("large proposal: %v", err)
	}
	if _, err := ParsePatchProposal(pad(patch, maxLargeOutputBytes+1)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("over-limit proposal: %v", err)
	}
	legacy := strings.Replace(patch, "1.6.0", "1.5.0", 1)
	if _, err := ParsePatchProposal(pad(legacy, MaxOutputBytes)); err != nil {
		t.Fatalf("legacy boundary: %v", err)
	}
	if _, err := ParsePatchProposal(pad(legacy, MaxOutputBytes+1)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("legacy over-limit proposal: %v", err)
	}

	g := NewGateway(NewScriptedProvider(), Options{}).(*gateway)
	var p PatchProposal
	if err := json.Unmarshal([]byte(patch), &p); err != nil {
		t.Fatal(err)
	}
	definition := *p.Operations[0].Definition
	doc := metadata.Document{SchemaVersion: metadata.LargeApplicationSchemaVersion, AppID: "app.probe", Namespace: definition.Namespace}
	for i := 0; i < 400; i++ {
		doc.Definitions = append(doc.Definitions, definition)
	}
	in := ContextInput{Task: TaskApplicationPatch, Request: "Check the schema", Draft: doc}
	c, err := g.BuildContext(in)
	if err != nil || c.Bytes <= MaxContextBytes {
		t.Fatalf("expanded context: size=%d err=%v", c.Bytes, err)
	}
	if err = g.checkContext(c, TaskApplicationPatch); err != nil {
		t.Fatal(err)
	}
	in.Draft.SchemaVersion = metadata.ToolWorkflowSchemaVersion
	if _, err = g.BuildContext(in); !errors.Is(err, ErrContextTooLarge) {
		t.Fatalf("legacy context size gate: %v", err)
	}
}
