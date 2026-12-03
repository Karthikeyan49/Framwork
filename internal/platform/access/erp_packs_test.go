package access

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Karthikeyan49/Framwork/internal/erp"
	"github.com/Karthikeyan49/Framwork/internal/erp/accounting"
	"github.com/Karthikeyan49/Framwork/internal/erp/erpdb"
	"github.com/Karthikeyan49/Framwork/internal/erp/inventory"
	"github.com/jackc/pgx/v5/pgconn"
)

const packID = "11111111-2222-4333-8444-555555555555"

// Every pack route has one exact pattern and a closed action; changes have a
// specific audit action, reads none; an ordinary record allow-list never
// reaches them (pack grants: TestERPPackServicePrincipalScope); the POST bodies are admitted and bounded at 64 KiB.
func TestERPPackRoutesAndActions(t *testing.T) {
	mux := http.NewServeMux()
	(API{}).registerERP(mux)
	cases := []struct{ method, path, action string }{
		{"GET", "/accounting/settings", "accounting.read"}, {"POST", "/accounting/settings", "accounting.manage"},
		{"GET", "/accounting/accounts", "accounting.read"}, {"GET", "/accounting/accounts/1100", "accounting.read"}, {"POST", "/accounting/accounts/AR.TRADE-1", "accounting.manage"},
		{"GET", "/accounting/periods", "accounting.read"}, {"POST", "/accounting/periods", "accounting.manage"}, {"POST", "/accounting/periods/" + packID + "/close", "accounting.manage"},
		{"GET", "/accounting/journals", "accounting.read"}, {"POST", "/accounting/journals", "accounting.post"}, {"GET", "/accounting/journals/" + packID, "accounting.read"},
		{"POST", "/accounting/journals/" + packID + "/post", "accounting.post"}, {"POST", "/accounting/journals/" + packID + "/reverse", "accounting.post"},
		{"GET", "/accounting/reports/trial-balance", "accounting.read"}, {"GET", "/accounting/reports/ledger", "accounting.read"},
		{"GET", "/inventory/items", "inventory.read"}, {"GET", "/inventory/items/SKU-1", "inventory.read"}, {"POST", "/inventory/items/SKU-1", "inventory.manage"},
		{"GET", "/inventory/locations", "inventory.read"}, {"POST", "/inventory/locations/WH1-A", "inventory.manage"},
		{"POST", "/inventory/movements", "inventory.move"}, {"GET", "/inventory/movements/" + packID, "inventory.read"}, {"GET", "/inventory/stock", "inventory.read"},
		{"POST", "/inventory/reservations", "inventory.move"}, {"POST", "/inventory/reservations/" + packID + "/release", "inventory.move"},
	}
	for _, c := range cases {
		r := httptest.NewRequest(c.method, erpTenant+c.path, nil)
		_, pattern := mux.Handler(r)
		if erpPatterns[pattern] != c.action || erpPackPatterns[pattern] != c.action {
			t.Fatalf("%s %s -> %q (%s)", c.method, c.path, pattern, erpPatterns[pattern])
		}
		write := c.method == "POST"
		if (erpWriteAction[pattern] != "") != write || write && !strings.HasPrefix(erpWriteAction[pattern], "erp.") {
			t.Fatalf("%s %s audit action %q", c.method, c.path, erpWriteAction[pattern])
		}
		r.Pattern = pattern
		if serviceRecordRoute(r, fakeAllowList{{"app.sales", "entity.invoice", "create"}: true}) {
			t.Fatalf("service principal reached %s", pattern)
		}
		if write && (POSTBodyLimit(r.URL.Path) != erpPackBodyBytes || !(API{}).AcceptsPOST(r.URL.Path)) {
			t.Fatal("pack bodies are admitted and bounded", c.path)
		}
	}
	if len(cases) != len(erpPackPatterns) {
		t.Fatalf("%d pack routes tested, %d registered", len(cases), len(erpPackPatterns))
	}
	// Negative controls: unregistered verbs and shapes, and the ADR074 routes keep their limit.
	for _, c := range [][2]string{{"DELETE", "/accounting/journals/" + packID}, {"PUT", "/inventory/movements"}, {"POST", "/inventory/stock"}, {"GET", "/accounting/journals/" + packID + "/post"}} {
		_, pattern := mux.Handler(httptest.NewRequest(c[0], erpTenant+c[1], nil))
		if erpPackPatterns[pattern] != "" {
			t.Fatal("unexpected pack route", c)
		}
	}
	for _, path := range []string{erpTenant + "/accounting/accounts/bad code", erpTenant + "/inventory/movements/x", erpTenant + "/accounting/journals/" + packID + "/delete"} {
		if erpPackPOST.MatchString(path) {
			t.Fatal("pack POST regex admitted", path)
		}
	}
	if POSTBodyLimit(erpTenant+"/fx-rates") != erpBodyBytes {
		t.Fatal("ADR074 body limit changed")
	}
}

// ADR075 delegates journal create/post/read, movement create/read, and
// reservation create/release. Each tuple grants only its own routes.
func TestERPPackServicePrincipalScope(t *testing.T) {
	mux := http.NewServeMux()
	(API{}).registerERP(mux)
	journal := fakeAllowList{{"erp.accounting", "entity.journal", "post"}: true}
	movement := fakeAllowList{{"erp.inventory", "entity.movement", "create"}: true}
	reservation := fakeAllowList{{"erp.inventory", "entity.reservation", "create"}: true}
	record := fakeAllowList{{"app.sales", "entity.invoice", "create"}: true, {"app.sales", "entity.invoice", "post"}: true}
	near := fakeAllowList{
		{"erp.accounting", "entity.journal", "create"}:     true,
		{"erp.inventory", "entity.movement", "query"}:      true,
		{"erp.inventory", "entity.reservation", "release"}: true,
	}
	cases := []struct {
		method, path               string
		journal, movement, reserve bool
	}{
		{"POST", "/accounting/journals", true, false, false},
		{"POST", "/accounting/journals/" + packID + "/post", true, false, false},
		{"GET", "/accounting/journals/" + packID, true, false, false},
		{"POST", "/inventory/movements", false, true, false},
		{"GET", "/inventory/movements/" + packID, false, true, false},
		{"POST", "/inventory/reservations", false, false, true},
		{"POST", "/inventory/reservations/" + packID + "/release", false, false, true},
		{"HEAD", "/accounting/journals/" + packID, false, false, false},
		{"HEAD", "/inventory/movements/" + packID, false, false, false},
		{"POST", "/accounting/journals/" + packID + "/reverse", false, false, false},
		{"GET", "/inventory/stock", false, false, false},
		{"GET", "/accounting/journals", false, false, false}, {"POST", "/accounting/settings", false, false, false}, {"POST", "/accounting/accounts/1100", false, false, false},
		{"POST", "/accounting/periods", false, false, false}, {"POST", "/accounting/periods/" + packID + "/close", false, false, false},
		{"GET", "/accounting/reports/trial-balance", false, false, false}, {"GET", "/accounting/reports/ledger", false, false, false},
		{"POST", "/inventory/items/SKU-1", false, false, false}, {"POST", "/inventory/locations/WH1-A", false, false, false}, {"GET", "/inventory/items", false, false, false},
		{"POST", "/number-series/sales.invoice", false, false, false}, {"POST", "/fx-rates", false, false, false},
	}
	for _, c := range cases {
		r := httptest.NewRequest(c.method, erpTenant+c.path, nil)
		_, r.Pattern = mux.Handler(r)
		if r.Pattern == "" {
			t.Fatalf("%s %s did not match an ERP route", c.method, c.path)
		}
		if serviceRecordRoute(r, journal) != c.journal || serviceRecordRoute(r, movement) != c.movement || serviceRecordRoute(r, reservation) != c.reserve {
			t.Fatalf("%s %s: principal scope", c.method, c.path)
		}
		if serviceRecordRoute(r, record) || serviceRecordRoute(r, near) {
			t.Fatalf("%s %s reached without the exact pack grant", c.method, c.path)
		}
	}
}

// Engine errors map to stable codes; every failed change is a rejection that
// rolls back its transaction, a failed read is an ordinary reply, and known
// aborts pass through to the retry loop.
func TestERPPackErrorMapping(t *testing.T) {
	cases := []struct {
		err    error
		status int
		code   string
	}{
		{erpdb.ErrInvalid, 400, "invalid_erp_request"}, {accounting.ErrLines, 400, "invalid_erp_request"}, {inventory.ErrMovement, 400, "invalid_erp_request"},
		{erp.ErrAmount, 422, "amount_not_rounded"}, {accounting.ErrUnbalanced, 422, "journal_unbalanced"}, {accounting.ErrAccount, 422, "account_not_postable"},
		{erpdb.ErrClosedPeriod, 422, "period_closed"}, {erpdb.ErrUnavailable, 422, "posting_unavailable"}, {accounting.ErrRate, 422, "posting_unavailable"},
		{inventory.ErrInsufficient, 409, "insufficient_stock"}, {inventory.ErrNegativeFIFO, 409, "insufficient_stock"}, {erpdb.ErrNotFound, 404, "erp_not_found"},
		{erpdb.ErrConflict, 409, "erp_conflict"}, {erpdb.ErrState, 409, "erp_state_conflict"}, {erpdb.ErrRequestReuse, 409, "request_key_reused"},
	}
	for _, c := range cases {
		got, err := packReply(accTrialBalance, nil, c.err)
		if err != nil || got.status != c.status || got.code != c.code {
			t.Fatal("read", c.err, got, err)
		}
		_, err = packReply(accJournalCreate, nil, c.err)
		var rejected *requestRejection
		if !errors.As(err, &rejected) || rejected.response.status != c.status || rejected.response.code != c.code {
			t.Fatal("a failed change must roll back", c.err, err)
		}
	}
	for _, code := range []string{"23514", "55000", "23505"} {
		_, err := packReply(accTrialBalance, nil, &pgconn.PgError{Code: code})
		var rejected *requestRejection
		if !errors.As(err, &rejected) || rejected.response.status != 409 {
			t.Fatal("database invariant", code, err)
		}
	}
	abort := &pgconn.PgError{Code: "40001"}
	if _, err := packReply(invMovementCreate, nil, abort); !errors.Is(err, abort) {
		t.Fatal("known abort must reach the retry loop", err)
	}
	if got, err := packReply(invStock, "ok", nil); err != nil || got.status != 200 || got.body != "ok" {
		t.Fatal("success", got, err)
	}
}
