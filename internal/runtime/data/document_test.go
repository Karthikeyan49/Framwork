package data

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/Karthikeyan49/Framwork/internal/compiler"
)

func TestCompleteReference(t *testing.T) {
	const parent = "a1234567-89ab-4321-8765-123456789abc"
	child := compiler.Entity{Fields: []compiler.Field{
		{ID: "parent", Type: "reference", ReferenceTo: "entity.parent"},
		{ID: "text", Type: "string"},
		{ID: "id", Type: "string", CoreID: true},
	}}
	valid := Query{RequireComplete: true, Filter: &Filter{Op: "eq", Field: "parent", Value: json.RawMessage(`"` + parent + `"`)}}
	for _, limit := range []int{0, maxDocumentChildren} {
		q := valid
		q.Limit = limit
		ref, err := completeReference(child, q)
		if err != nil || ref.parentID != parent || ref.field.ReferenceTo != "entity.parent" {
			t.Fatalf("valid reference with limit %d: %+v, %v", limit, ref, err)
		}
	}
	for name, change := range map[string]func(*Query){
		"missing filter": func(q *Query) { q.Filter = nil },
		"wrong operator": func(q *Query) { q.Filter.Op = "neq" },
		"nested":         func(q *Query) { q.Filter.Args = []Filter{{Op: "eq"}} },
		"nonreference":   func(q *Query) { q.Filter.Field = "text" },
		"core ID":        func(q *Query) { q.Filter.Field = "id" },
		"unknown field":  func(q *Query) { q.Filter.Field = "missing" },
		"missing value":  func(q *Query) { q.Filter.Value = nil },
		"null parent":    func(q *Query) { q.Filter.Value = json.RawMessage("null") },
		"number parent":  func(q *Query) { q.Filter.Value = json.RawMessage("1") },
		"bad UUID":       func(q *Query) { q.Filter.Value = json.RawMessage(`"bad"`) },
		"uppercase UUID": func(q *Query) { q.Filter.Value = json.RawMessage(`"A1234567-89ab-4321-8765-123456789abc"`) },
		"point":          func(q *Query) { q.RecordID = parent },
		"cursor":         func(q *Query) { q.After = "cursor" },
		"lower limit":    func(q *Query) { q.Limit = MaxPage },
		"higher limit":   func(q *Query) { q.Limit = maxDocumentChildren + 1 },
		"sort":           func(q *Query) { q.Sort = &Sort{} },
		"join":           func(q *Query) { q.Join = &Join{} },
		"search":         func(q *Query) { q.Search = &Search{} },
		"aggregate":      func(q *Query) { q.Aggregate = &Aggregate{} },
	} {
		t.Run(name, func(t *testing.T) {
			q, filter := valid, *valid.Filter
			q.Filter = &filter
			change(&q)
			if _, err := completeReference(child, q); !errors.Is(err, ErrInvalid) {
				t.Fatalf("invalid request: %v", err)
			}
		})
	}
}
