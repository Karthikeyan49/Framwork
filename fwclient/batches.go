// Package fwclient provides typed Framework HTTP API calls.
package fwclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type Client struct {
	BaseURL string
	HTTP    *http.Client
	Bearer  func(context.Context) (string, error)
}

type BatchScope struct {
	Revision       int64  `json:"revision,omitempty"`
	DatasetID      string `json:"dataset_id,omitempty"`
	BindingVersion int64  `json:"binding_version,omitempty"`
}

type BatchRequest struct {
	Key   string     `json:"key"`
	Scope BatchScope `json:"scope"`
	Steps []Step     `json:"steps"`
}

type Cancellation struct {
	Field  string `json:"field"`
	Option string `json:"option"`
}

type RecordStep struct {
	Entity          string         `json:"entity"`
	ID              string         `json:"id,omitempty"`
	ExpectedVersion int64          `json:"expected_version,omitempty"`
	Values          map[string]any `json:"values"`
	Cancel          *Cancellation  `json:"cancel,omitempty"`
}

type Source struct {
	AppID    string `json:"app_id"`
	EntityID string `json:"entity_id"`
	RecordID string `json:"record_id"`
}

type JournalLine struct {
	Account  string `json:"account"`
	Side     string `json:"side"`
	Amount   string `json:"amount"`
	Currency string `json:"currency"`
	TaxRef   string `json:"tax_ref,omitempty"`
	Memo     string `json:"memo,omitempty"`
}

type JournalPost struct {
	JournalDate string        `json:"journal_date"`
	Description string        `json:"description,omitempty"`
	Lines       []JournalLine `json:"lines"`
	Source      *Source       `json:"source,omitempty"`
}

type MovementKind string

const (
	ReceiptMovement    MovementKind = "receipt"
	IssueMovement      MovementKind = "issue"
	TransferMovement   MovementKind = "transfer"
	AdjustmentMovement MovementKind = "adjustment"
)

type StockMovement struct {
	Kind             MovementKind `json:"kind"`
	Item             string       `json:"item"`
	MovementDate     string       `json:"movement_date"`
	Quantity         string       `json:"quantity"`
	UnitCost         string       `json:"unit_cost,omitempty"`
	Location         string       `json:"location,omitempty"`
	FromLocation     string       `json:"from_location,omitempty"`
	ToLocation       string       `json:"to_location,omitempty"`
	Reason           string       `json:"reason,omitempty"`
	PostToAccounting bool         `json:"post_to_accounting,omitempty"`
	OffsetAccount    string       `json:"offset_account,omitempty"`
	Source           *Source      `json:"source,omitempty"`
}

type AccountMaster struct {
	Code             string `json:"code"`
	Name             string `json:"name"`
	Type             string `json:"type"`
	Parent           string `json:"parent,omitempty"`
	Currency         string `json:"currency,omitempty"`
	Postable         bool   `json:"postable"`
	Active           bool   `json:"active"`
	ExpectedRevision int64  `json:"expected_revision"`
}

type ItemMaster struct {
	Code              string  `json:"code"`
	Name              string  `json:"name"`
	UOM               string  `json:"uom"`
	Valuation         string  `json:"valuation"`
	Currency          string  `json:"currency"`
	InventoryAccount  string  `json:"inventory_account,omitempty"`
	COGSAccount       string  `json:"cogs_account,omitempty"`
	AdjustmentAccount string  `json:"adjustment_account,omitempty"`
	Reference         *Source `json:"reference,omitempty"`
	ExpectedRevision  int64   `json:"expected_revision"`
}

type LocationMaster struct {
	Code             string `json:"code"`
	Warehouse        string `json:"warehouse"`
	Name             string `json:"name"`
	AllowNegative    bool   `json:"allow_negative"`
	Active           bool   `json:"active"`
	ExpectedRevision int64  `json:"expected_revision"`
}

type Step struct {
	Create   *RecordStep     `json:"create,omitempty"`
	Patch    *RecordStep     `json:"patch,omitempty"`
	Journal  *JournalPost    `json:"journal,omitempty"`
	Movement *StockMovement  `json:"movement,omitempty"`
	Account  *AccountMaster  `json:"account,omitempty"`
	Item     *ItemMaster     `json:"item,omitempty"`
	Location *LocationMaster `json:"location,omitempty"`
}

func CreateRecord(entity string, values map[string]any, cancel Cancellation) Step {
	if values == nil {
		values = map[string]any{}
	}
	return Step{Create: &RecordStep{Entity: entity, Values: values, Cancel: &cancel}}
}

func PatchRecord(entity, id string, expectedVersion int64, values map[string]any) Step {
	return Step{Patch: &RecordStep{Entity: entity, ID: id, ExpectedVersion: expectedVersion, Values: values}}
}

func PostJournal(request JournalPost) Step    { return Step{Journal: &request} }
func MoveStock(request StockMovement) Step    { return Step{Movement: &request} }
func PutAccount(request AccountMaster) Step   { return Step{Account: &request} }
func PutItem(request ItemMaster) Step         { return Step{Item: &request} }
func PutLocation(request LocationMaster) Step { return Step{Location: &request} }

// StepID is a reference to the record created at a one-based step index.
func StepID(index int) string { return "$step:" + strconv.Itoa(index) + ".id" }

type BatchReceipt struct {
	ID                   string    `json:"id"`
	Key                  string    `json:"key"`
	StepCount            int       `json:"step_count"`
	CreatedRecordIDs     []string  `json:"created_record_ids"`
	JournalIDs           []string  `json:"journal_ids"`
	MovementIDs          []string  `json:"movement_ids"`
	CreatedAccountCodes  []string  `json:"created_account_codes,omitempty"`
	UpdatedAccountCodes  []string  `json:"updated_account_codes,omitempty"`
	CreatedItemCodes     []string  `json:"created_item_codes,omitempty"`
	UpdatedItemCodes     []string  `json:"updated_item_codes,omitempty"`
	CreatedLocationCodes []string  `json:"created_location_codes,omitempty"`
	UpdatedLocationCodes []string  `json:"updated_location_codes,omitempty"`
	CommittedAt          time.Time `json:"committed_at"`
	Caller               string    `json:"caller"`
	ContentHash          string    `json:"content_hash"`
	ReversesID           string    `json:"reverses_id,omitempty"`
}

type BatchError struct {
	Status    int    `json:"-"`
	Code      string `json:"code"`
	StepIndex int    `json:"step_index"`
	RequestID string `json:"request_id"`
}

func (e *BatchError) Error() string {
	if e.StepIndex > 0 {
		return fmt.Sprintf("framework batch step %d: %s (HTTP %d)", e.StepIndex, e.Code, e.Status)
	}
	return fmt.Sprintf("framework batch: %s (HTTP %d)", e.Code, e.Status)
}

func (c Client) SubmitBatch(ctx context.Context, tenant, app string, request BatchRequest) (BatchReceipt, error) {
	return c.postBatch(ctx, batchPath(tenant, app), request)
}

type BatchReversal struct {
	Date                string `json:"date"`
	OriginalContentHash string `json:"original_content_hash"`
}

func (c Client) ReverseBatch(ctx context.Context, tenant, app, id string, request BatchReversal) (BatchReceipt, error) {
	return c.postBatch(ctx, batchPath(tenant, app)+"/"+url.PathEscape(id)+"/reverse", request)
}

func batchPath(tenant, app string) string {
	return "/v1/tenants/" + url.PathEscape(tenant) + "/preview/" + url.PathEscape(app) + "/batches"
}

func (c Client) postBatch(ctx context.Context, endpoint string, in any) (BatchReceipt, error) {
	var receipt BatchReceipt
	body, err := json.Marshal(in)
	if err != nil {
		return receipt, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.BaseURL, "/")+endpoint, bytes.NewReader(body))
	if err != nil {
		return receipt, err
	}
	// A redirect must not replay a mutation to a different endpoint.
	req.GetBody = nil
	req.Header.Set("Content-Type", "application/json")
	if c.Bearer != nil {
		token, err := c.Bearer(ctx)
		if err != nil {
			return receipt, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := c.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	noRedirect := *client
	noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := noRedirect.Do(req)
	if err != nil {
		return receipt, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		failure := &BatchError{Status: res.StatusCode, Code: "unexpected_response"}
		var received BatchError
		if err = json.NewDecoder(io.LimitReader(res.Body, 8192)).Decode(&received); err == nil && received.Code != "" {
			received.Status = res.StatusCode
			failure = &received
		}
		return receipt, failure
	}
	err = json.NewDecoder(io.LimitReader(res.Body, 5<<20)).Decode(&receipt)
	if err != nil {
		return BatchReceipt{}, err
	}
	return receipt, nil
}
