package access

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Karthikeyan49/Framwork/internal/audit"
	"github.com/Karthikeyan49/Framwork/internal/erp/erpdb"
	"github.com/Karthikeyan49/Framwork/internal/metadata"
	"github.com/Karthikeyan49/Framwork/internal/platform/httpserver"
	"github.com/Karthikeyan49/Framwork/internal/policy"
	"github.com/Karthikeyan49/Framwork/internal/runtime/data"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
)

const batchTestKey = "11111111-1111-4111-8111-111111111111"

func TestBatchStepReferences(t *testing.T) {
	prior := []batchCreated{{ID: batchTestKey, Entity: "entity.contacts"}, {}}
	for _, invalid := range []string{"$step:0.id", "$step:2.id", "$step:3.id", "$step:01.id", "$step:+1.id", "$step:1.version", "$step:1.id suffix"} {
		if _, _, err := batchReference(invalid, prior); !errors.Is(err, errBatchRef) {
			t.Fatalf("accepted %q", invalid)
		}
	}
	step := batchStep{Patch: &batchRecordStep{Entity: prior[0].Entity, ID: "$step:1.id", Values: map[string]any{"field.contacts.parent": "$step:1.id", "field.contacts.name": "literal"}}}
	if err := step.resolve("app.contacts", prior); err != nil || step.Patch.ID != batchTestKey ||
		step.Patch.Values["field.contacts.parent"] != batchTestKey || step.Patch.Values["field.contacts.name"] != "literal" {
		t.Fatal("batch patch reference did not resolve", err)
	}
	movement := batchStep{Movement: &erpdb.MovementRequest{Source: &erpdb.Source{AppID: "app.other", EntityID: prior[0].Entity, RecordID: "$step:1.id"}}}
	if err := movement.resolve("app.contacts", prior); !errors.Is(err, errBatchRef) {
		t.Fatal("source reference crossed applications")
	}
	movement.Movement.Source.AppID = "app.contacts"
	if err := movement.resolve("app.contacts", prior); err != nil || movement.Movement.Source.RecordID != batchTestKey {
		t.Fatal("legal source reference refused")
	}
}

func TestBatchEnvelopeLimits(t *testing.T) {
	envelope := func(steps string) []byte {
		return []byte(`{"steps":[` + steps + `],"key":"` + batchTestKey + `","scope":{"revision":1}}`)
	}
	good := envelope(`{"create":{}}`)
	in, index, err := inspectBatch(good, 1)
	if err != nil || index != 0 || in.Count != 1 || good[in.StepOffset] != '[' {
		t.Fatal("valid envelope", in, index, err)
	}
	if _, index, err = inspectBatch(envelope(`{},{}`), 1); !errors.Is(err, errBatchLimit) || index != 2 {
		t.Fatal("first excess step was not identified", index, err)
	}
	large := envelope(`{"create":"` + strings.Repeat("x", data.MaxRecordBytes) + `"}`)
	if _, index, err = inspectBatch(large, 1); !errors.Is(err, errBatchRequest) || index != 1 {
		t.Fatal("large step accepted", index, err)
	}
	for _, invalid := range [][]byte{envelope(""), append(good, []byte("{}")...), []byte(`{"steps":[{}],"key":"` + batchTestKey + `","scope":{"revision":1,"revision":2}}`)} {
		if _, _, err = inspectBatch(invalid, 2); !errors.Is(err, errBatchRequest) {
			t.Fatal("accepted malformed envelope", err)
		}
	}
	var step batchStep
	if err = exactBatchBody([]byte(`{"create":{},"create":{}}`), &step); !errors.Is(err, errBatchRequest) {
		t.Fatal("accepted duplicate step member", err)
	}
	if err = exactBatchBody([]byte(`{"journal":{"post":false}}`), &step); !errors.Is(err, errBatchRequest) {
		t.Fatal("accepted a draft journal request in a posting step", err)
	}
}

func TestBatchHashAndChangedRequestKey(t *testing.T) {
	const expected = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	if got := batchHash([]byte("abc")); got != expected || got != batchHash([]byte("abc")) || got == batchHash([]byte("abc ")) {
		t.Fatal("incorrect exact-body digest", got)
	}
	r := batchReceipt{ID: batchTestKey, ContentHash: expected, StepCount: 1}
	var evidence audit.Entry
	db := sql.OpenDB(batchReceiptDB{})
	t.Cleanup(func() { _ = db.Close() })
	replay, err := replayBatch(context.Background(), db, tenant.Access{}, &evidence, r, expected, "")
	replayed, ok := replay.body.(batchReceipt)
	if err != nil || !ok || replayed.ID != r.ID || replayed.ContentHash != expected ||
		len(replayed.CreatedRecordIDs) != 1 || replayed.CreatedRecordIDs[0] != batchTestKey || evidence.Action != "batch.replayed" {
		t.Fatal("matching request did not recover the original receipt", err)
	}
	_, err = replayBatch(context.Background(), nil, tenant.Access{}, &evidence, r, batchHash([]byte("abc ")), "")
	var rejection *requestRejection
	if !errors.As(err, &rejection) || rejection.response.status != 409 || rejection.response.code != "batch_key_reused" {
		t.Fatal("changed body did not refuse before receipt read", err)
	}
	if a, b := batchKey(batchTestKey, "journal", 1), batchKey(batchTestKey, "movement", 1); !tenant.ValidID(a) || a == b || a != batchKey(batchTestKey, "journal", 1) {
		t.Fatal("step keys lack stable domain separation")
	}
	raw, err := json.Marshal(r)
	if err != nil || !strings.Contains(string(raw), expected) {
		t.Fatal("receipt digest missing from wire format", err)
	}
}

type batchReceiptDB struct{ securityIdentityDB }

func (d batchReceiptDB) Connect(context.Context) (driver.Conn, error) { return d, nil }
func (d batchReceiptDB) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	if !strings.Contains(query, "FROM runtime.command_batch_steps") {
		return nil, errors.New("unexpected receipt read")
	}
	return &securityIdentityRow{columns: []string{"kind", "record", "journal", "movement", "master", "created"},
		values: []driver.Value{"create", batchTestKey, "", "", "", false}}, nil
}

func TestBatchRoutesAndByteLimit(t *testing.T) {
	a := API{PreviewEnabled: true, Registry: &metadata.Registry{}, CommandBatches: true}
	path := "/v1/tenants/" + batchTestKey + "/preview/app.contacts/batches"
	if !a.AcceptsPOST(path) || POSTBodyLimit(path) != batchHardMaxBytes ||
		!a.AcceptsPOST(path+"/"+batchTestKey+"/reverse") || POSTBodyLimit(path+"/"+batchTestKey+"/reverse") != batchReverseBytes ||
		a.AcceptsPOST(path+"/garbage/reverse") {
		t.Fatal("unexpected transport batch admission")
	}
	a.CommandBatches = false
	if a.AcceptsPOST(path) {
		t.Fatal("batch POST was enabled without opt-in")
	}

	auth, sign := securitySigner(t)
	a.CommandBatches, a.BatchMaxBytes, a.Auth = true, 1024, auth
	a.Policy, a.Audit = policy.Native{}, audit.Postgres{}
	handler := httpserver.Handler(httpserver.Options{Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)), Register: a.Register, AllowPOST: a.AcceptsPOST, POSTBodyLimit: POSTBodyLimit})
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(strings.Repeat("x", 1025)))
	r.Header.Set("Authorization", "Bearer "+sign("batch-fixture", nil))
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != 413 || !strings.Contains(w.Body.String(), "batch_body_too_large") {
		t.Fatalf("byte limit crossed the database boundary: HTTP %d", w.Code)
	}
}
