package portability

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestEncodeRecordsIsDeterministicJSONLines(t *testing.T) {
	h := RecordsHeader{AppID: "app.procurement", EntityID: "entity.vendor", Revision: 4, IRHash: strings.Repeat("a", 64), DictionaryHash: strings.Repeat("b", 64), Fields: []string{"field.vendor.id", "field.vendor.name"}, Next: "cursor"}
	records := []ExportedRecord{
		{ID: "r1", Version: 2, Values: map[string]any{"field.vendor.name": "<b>Acme</b>", "field.vendor.id": "V-1"}},
		{ID: "r2", Version: 1},
	}
	first, err := EncodeRecords(h, records)
	if err != nil {
		t.Fatal(err)
	}
	second, _ := EncodeRecords(h, records)
	if !bytes.Equal(first, second) {
		t.Fatal("not deterministic")
	}
	lines := strings.Split(strings.TrimSuffix(string(first), "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("lines %q", lines)
	}
	var header RecordsHeader
	if err = json.Unmarshal([]byte(lines[0]), &header); err != nil || header.Format != RecordsFormat || header.Count != 2 || header.Next != "cursor" {
		t.Fatalf("header %s %v", lines[0], err)
	}
	if lines[1] != `{"id":"r1","version":2,"values":{"field.vendor.id":"V-1","field.vendor.name":"<b>Acme</b>"}}` || lines[2] != `{"id":"r2","version":1,"values":{}}` {
		t.Fatalf("records %q", lines[1:])
	}
	if _, err = EncodeRecords(h, make([]ExportedRecord, MaxRecordsPerPage+1)); err == nil {
		t.Fatal("oversized page accepted")
	}
	h.Fields = nil
	if _, err = EncodeRecords(h, nil); err == nil {
		t.Fatal("header without its field list accepted")
	}
}
