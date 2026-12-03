package portability

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// Set FRAMEWORK_UPDATE_GOLDEN=1 to rewrite the golden files after an intended format change (a
// format change is a new DictionaryFormat, never an edit of data-dictionary-v1).
func golden(t *testing.T, path string, got []byte) {
	t.Helper()
	if os.Getenv("FRAMEWORK_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n")), got) {
		t.Fatalf("%s differs from the generated dictionary:\n%s", path, got)
	}
}

func TestDictionaryGolden(t *testing.T) {
	b := exportFixture(t, nil)
	d, err := BuildDictionary(b.Program())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := d.JSON()
	if err != nil {
		t.Fatal(err)
	}
	var indented bytes.Buffer
	if err = json.Indent(&indented, raw, "", "  "); err != nil {
		t.Fatal(err)
	}
	golden(t, "testdata/procurement.dictionary.golden.json", indented.Bytes())
	golden(t, "testdata/procurement.dictionary.golden.md", d.Markdown())
	if !bytes.Equal(b.File(DictionaryJSONPath), raw) || !bytes.Equal(b.File(DictionaryMDPath), d.Markdown()) {
		t.Fatal("the bundle does not carry the dictionary of its own program")
	}
}

func TestDictionaryContent(t *testing.T) {
	d, err := BuildDictionary(exportFixture(t, nil).Program())
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Entities) != 2 || d.Entities[0].ID != "entity.order" || d.Entities[1].ID != "entity.vendor" {
		t.Fatalf("entities %+v", d.Entities)
	}
	order, vendor := d.Entities[0], d.Entities[1]
	if len(order.Unique) != 1 || order.Unique[0].ID != "unique.order.vendor_number" || strings.Join(order.Unique[0].Fields, ",") != "field.order.number,field.order.vendor" {
		t.Fatalf("composite unique %+v", order.Unique)
	}
	unique := map[string]bool{}
	for _, f := range vendor.Fields {
		unique[f.ID] = f.Unique
	}
	if !unique["field.vendor.code"] || unique["field.vendor.name"] {
		t.Fatal("single-field uniqueness not described", unique)
	}
	if len(vendor.Refs) != 1 || vendor.Refs[0].FieldID != "field.order.vendor" {
		t.Fatalf("reverse references %+v", vendor.Refs)
	}
	if len(d.Relationships) != 1 || d.Relationships[0].Cardinality != "many_to_one" {
		t.Fatalf("relationships %+v", d.Relationships)
	}
	w := d.Policies.Workflows
	if len(w) != 1 || len(w[0].ApprovalStates) != 1 || strings.Join(w[0].ApprovalStates[0].Roles, ",") != "admin,owner" || len(w[0].Tools) != 2 || w[0].Tools[1].SideEffect != "WRITE" || w[0].Tools[1].Approval != "REQUIRED" {
		t.Fatalf("workflow summary %+v", w)
	}
	if len(d.Policies.Rules) != 1 || d.Policies.Access != AccessSummary {
		t.Fatalf("policies %+v", d.Policies)
	}
}

// An authored label cannot break the Markdown table or inject markup (negative control: plain
// labels are rendered as written).
func TestDictionaryMarkdownEscapesLabels(t *testing.T) {
	if got := escapeMarkdown("Total"); got != "Total" {
		t.Fatal("plain label changed:", got)
	}
	got := escapeMarkdown("a|b\n<script>[x](y)`z`")
	if strings.ContainsAny(strings.NewReplacer(`\|`, "", `\<`, "", `\>`, "", `\[`, "", `\]`, "", `\(`, "", `\)`, "", "\\`", "").Replace(got), "|\n<>[]()`") {
		t.Fatal("label not inert:", got)
	}
	md := string(exportFixture(t, nil).File(DictionaryMDPath))
	if !strings.Contains(md, `Vendor code \| short`) {
		t.Fatal("fixture label with a pipe was not escaped")
	}
}
