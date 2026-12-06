package access

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"

	"github.com/Karthikeyan49/Framwork/internal/erp/accounting"
	"github.com/Karthikeyan49/Framwork/internal/erp/erpdb"
	"github.com/Karthikeyan49/Framwork/internal/metadata"
	"github.com/Karthikeyan49/Framwork/internal/runtime/data"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
)

var (
	errBatchRequest = errors.New("invalid batch")
	errBatchLimit   = errors.New("batch step limit")
	errBatchRef     = errors.New("invalid batch reference")
)

type batchScope struct {
	Revision       int64  `json:"revision,omitempty"`
	DatasetID      string `json:"dataset_id,omitempty"`
	BindingVersion int64  `json:"binding_version,omitempty"`
}

func (s batchScope) valid() bool {
	return s.Revision > 0 && s.Revision <= 1e9 && s.DatasetID == "" && s.BindingVersion == 0 ||
		s.Revision == 0 && tenant.ValidID(s.DatasetID) && s.BindingVersion > 0
}

type batchCancellation struct {
	Field  string `json:"field"`
	Option string `json:"option"`
}

type batchRecordStep struct {
	Entity          string             `json:"entity"`
	ID              string             `json:"id,omitempty"`
	ExpectedVersion int64              `json:"expected_version,omitempty"`
	Values          map[string]any     `json:"values"`
	Cancel          *batchCancellation `json:"cancel,omitempty"`
}

type batchStep struct {
	Create   *batchRecordStep       `json:"create,omitempty"`
	Patch    *batchRecordStep       `json:"patch,omitempty"`
	Journal  *batchJournalStep      `json:"journal,omitempty"`
	Movement *erpdb.MovementRequest `json:"movement,omitempty"`
	Account  *batchAccountStep      `json:"account,omitempty"`
	Item     *batchItemStep         `json:"item,omitempty"`
	Location *batchLocationStep     `json:"location,omitempty"`
}

type batchMasterInput struct {
	Code             string `json:"code"`
	ExpectedRevision *int64 `json:"expected_revision"`
}

type batchAccountStep struct {
	batchMasterInput
	accountFields
}

type batchItemStep struct {
	batchMasterInput
	itemFields
}

type batchLocationStep struct {
	batchMasterInput
	locationFields
}

type batchJournalStep struct {
	JournalDate string            `json:"journal_date"`
	Description string            `json:"description,omitempty"`
	Lines       []accounting.Line `json:"lines"`
	Source      *erpdb.Source     `json:"source,omitempty"`
}

type batchRequest struct {
	Key        string
	Scope      batchScope
	StepOffset int64
	Count      int
}

func batchHash(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// batchKey derives a domain-separated UUID from the server-assigned batch ID.
// A client-supplied pack request key could replay an unrelated original posting.
func batchKey(id, kind string, step int) string {
	s := batchHash([]byte("command-batch-v1/" + id + "/" + kind + "/" + strconv.Itoa(step)))
	return s[0:8] + "-" + s[8:12] + "-4" + s[13:16] + "-8" + s[17:20] + "-" + s[20:32]
}

func exactBatchBody(raw []byte, target any) error {
	if _, err := metadata.DecodeJSON(raw); err != nil {
		return errBatchRequest
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	d.UseNumber()
	if err := d.Decode(target); err != nil {
		return errBatchRequest
	}
	return nil
}

// inspectBatch reads only the envelope and one raw step at a time. It counts
// steps before any mutations and leaves typed step interpretation to execution.
func inspectBatch(raw []byte, maxSteps int) (batchRequest, int, error) {
	var in batchRequest
	d := json.NewDecoder(bytes.NewReader(raw))
	if open, err := d.Token(); err != nil || open != json.Delim('{') {
		return in, 0, errBatchRequest
	}
	seen := make(map[string]bool, 3)
	for d.More() {
		token, err := d.Token()
		key, ok := token.(string)
		if err != nil || !ok || seen[key] {
			return in, 0, errBatchRequest
		}
		seen[key] = true
		switch key {
		case "key":
			if d.Decode(&in.Key) != nil || !tenant.ValidID(in.Key) {
				return in, 0, errBatchRequest
			}
		case "scope":
			var scope json.RawMessage
			if d.Decode(&scope) != nil || exactBatchBody(scope, &in.Scope) != nil || !in.Scope.valid() {
				return in, 0, errBatchRequest
			}
		case "steps":
			if open, err := d.Token(); err != nil || open != json.Delim('[') {
				return in, 0, errBatchRequest
			}
			in.StepOffset = d.InputOffset() - 1
			var rawStep json.RawMessage
			for d.More() {
				in.Count++
				if in.Count > maxSteps {
					return in, in.Count, errBatchLimit
				}
				if d.Decode(&rawStep) != nil || len(rawStep) > data.MaxRecordBytes {
					return in, in.Count, errBatchRequest
				}
			}
			if close, err := d.Token(); err != nil || close != json.Delim(']') {
				return in, 0, errBatchRequest
			}
		default:
			return in, 0, errBatchRequest
		}
	}
	close, err := d.Token()
	if err != nil || close != json.Delim('}') || in.Count == 0 || !seen["key"] || !seen["scope"] {
		return in, 0, errBatchRequest
	}
	if _, err = d.Token(); err != io.EOF {
		return in, 0, errBatchRequest
	}
	return in, 0, nil
}

type batchCreated struct{ ID, Entity string }

func batchReference(value string, prior []batchCreated) (batchCreated, bool, error) {
	raw, special := strings.CutPrefix(value, "$step:")
	if !special {
		return batchCreated{ID: value}, false, nil
	}
	number, ok := strings.CutSuffix(raw, ".id")
	index, err := strconv.Atoi(number)
	if !ok || err != nil || index < 1 || index > len(prior) || strconv.Itoa(index) != number || prior[index-1].ID == "" {
		return batchCreated{}, true, errBatchRef
	}
	return prior[index-1], true, nil
}

func (s batchStep) resolve(app string, prior []batchCreated) error {
	record := s.Create
	if s.Patch != nil {
		record = s.Patch
		ref, special, err := batchReference(record.ID, prior)
		if err != nil || special && ref.Entity != record.Entity {
			return errBatchRef
		}
		record.ID = ref.ID
	}
	if record != nil {
		for field, v := range record.Values {
			if input, ok := v.(string); ok {
				ref, _, err := batchReference(input, prior)
				if err != nil {
					return err
				}
				record.Values[field] = ref.ID
			}
		}
	}
	var source *erpdb.Source
	if s.Journal != nil {
		source = s.Journal.Source
	} else if s.Movement != nil {
		source = s.Movement.Source
	} else if s.Item != nil {
		source = s.Item.Reference
	}
	if source != nil {
		ref, special, err := batchReference(source.RecordID, prior)
		if err != nil || special && (source.AppID != app || source.EntityID != ref.Entity) {
			return errBatchRef
		}
		source.RecordID = ref.ID
	}
	return nil
}

func (s batchStep) kind() string {
	var kind string
	for _, step := range [...]struct {
		kind string
		set  bool
	}{
		{"create", s.Create != nil}, {"patch", s.Patch != nil},
		{"journal", s.Journal != nil}, {"movement", s.Movement != nil},
		{"account", s.Account != nil}, {"item", s.Item != nil}, {"location", s.Location != nil},
	} {
		if step.set {
			if kind != "" {
				return ""
			}
			kind = step.kind
		}
	}
	return kind
}
