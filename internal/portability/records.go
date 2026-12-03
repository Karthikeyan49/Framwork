package portability

import (
	"bytes"
	"encoding/json"
	"errors"
)

// RecordsFormat identifies the per-entity JSON Lines record export (ADR077 section 5).
const RecordsFormat = "entity-records-v1"

// MaxRecordsPerPage is the page size of one export call; it is the data runtime's query page.
const MaxRecordsPerPage = 100

// RecordsHeader is the first line of an export page. It binds the records to the program they were
// read through and to the data dictionary that describes their fields. Next is the opaque cursor of
// the following page ("" at the end).
type RecordsHeader struct {
	Format         string   `json:"format"`
	AppID          string   `json:"app_id"`
	EntityID       string   `json:"entity_id"`
	Revision       int64    `json:"metadata_revision"`
	DatasetID      string   `json:"dataset_id,omitempty"`
	Binding        int64    `json:"binding_version,omitempty"`
	IRHash         string   `json:"ir_hash"`
	DictionaryHash string   `json:"dictionary_hash"`
	Fields         []string `json:"fields"`
	Count          int      `json:"count"`
	Next           string   `json:"next"`
}

// ExportedRecord is one exported line: the record identity and the values the caller may read.
// Ownership, actor ids and timestamps are tenant facts, not portable data, and are not exported.
type ExportedRecord struct {
	ID      string         `json:"id"`
	Version int64          `json:"version"`
	Values  map[string]any `json:"values"`
}

// EncodeRecords writes the header line and one line per record. encoding/json sorts map keys, so
// the same records give the same bytes; HTML characters are not escaped (the media type is JSON
// Lines, never HTML), and each line ends with "\n".
func EncodeRecords(h RecordsHeader, records []ExportedRecord) ([]byte, error) {
	if len(records) > MaxRecordsPerPage || h.Fields == nil {
		return nil, errors.New("invalid record export page")
	}
	h.Format, h.Count = RecordsFormat, len(records)
	var b bytes.Buffer
	encoder := json.NewEncoder(&b)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(h); err != nil {
		return nil, err
	}
	for _, r := range records {
		if r.Values == nil {
			r.Values = map[string]any{}
		}
		if err := encoder.Encode(r); err != nil {
			return nil, err
		}
	}
	return b.Bytes(), nil
}
