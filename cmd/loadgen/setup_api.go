package main

import (
	"context"
	"crypto/rsa"
	"errors"
	"fmt"
	"net/http"

	"github.com/Karthikeyan49/Framwork/internal/erp/erpdb"
	"github.com/Karthikeyan49/Framwork/internal/metadata"
	"github.com/Karthikeyan49/Framwork/internal/runtime/data"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
)

func tenantPath(id string) string    { return "/v1/tenants/" + id }
func previewPath(root string) string { return root + "/preview/" + dataApp + "/versions/1" }
func contactPath(root string) string { return previewPath(root) + "/entities/entity.contact" }

func seedAPI(ctx context.Context, c apiClient, f fixture, key *rsa.PrivateKey) error {
	if _, err := c.pool(ctx); err != nil {
		return err
	}
	small, smallHash, err := fixtureSource(dataApp, false)
	if err != nil {
		return err
	}
	large, largeHash, err := fixtureSource(largeApp, true)
	if err != nil {
		return err
	}
	for i := range f.Tenants {
		if err = seedTenantAPI(ctx, c, f, i, key, small, large, smallHash, largeHash); err != nil {
			return fmt.Errorf("synthetic tenant %d setup stopped: %w", i, err)
		}
	}
	return nil
}

func seedTenantAPI(ctx context.Context, c apiClient, f fixture, i int, key *rsa.PrivateKey, small, large metadata.Source, smallHash, largeHash string) error {
	root := tenantPath(f.tenant(i))
	token, err := devToken(key, f.subject(i, 0))
	if err != nil {
		return err
	}
	for _, doc := range []struct {
		source metadata.Source
		hash   string
	}{{small, smallHash}, {large, largeHash}} {
		path := root + "/metadata/" + doc.source.AppID() + "/versions"
		if s := c.call(ctx, "publish", http.MethodPost, path, token, map[string]any{"expected_revision": 0, "document": doc.source.JSON()}, nil); s.err() != nil {
			return s.err()
		}
		var witness struct {
			Hash string `json:"ir_hash"`
		}
		if s := c.call(ctx, "compile", http.MethodGet, path+"/1/compile", token, nil, &witness); s.err() != nil || witness.Hash != doc.hash {
			return errors.New("published source does not match the fixture IR")
		}
	}
	var baseline data.Page
	if s := c.call(ctx, "fixture_check", http.MethodPost, contactPath(root)+"/query", token, documentQuery(f.parent(i)), &baseline); s.err() != nil || len(baseline.Records) != 7 {
		return errors.New("synthetic document is missing, incomplete or has an unexpected row count")
	}
	for _, index := range []struct {
		path   string
		unique bool
	}{
		{"/unique-constraints/" + constraint, true},
		{"/search-indexes/field.contact.memo", false},
		{"/indexes/field.contact.balance", false},
	} {
		if err = buildIndex(ctx, c, contactPath(root)+index.path, token, index.unique); err != nil {
			return err
		}
	}
	return seedERP(ctx, c, root+"/erp", token)
}

func buildIndex(ctx context.Context, c apiClient, path, owner string, unique bool) error {
	var info struct {
		State      string `json:"state"`
		Checkpoint int64  `json:"checkpoint"`
		Generation int64  `json:"generation"`
	}
	register := map[string]int64{}
	if unique {
		register["expected_generation"] = 0
	}
	if s := c.call(ctx, "index_register", http.MethodPost, path+"/register", owner, register, &info); s.err() != nil {
		return s.err()
	}
	for attempts := range 1002 {
		if info.State == "READY" {
			return nil
		}
		if attempts == 1001 || (info.State != "BUILDING" && info.State != "REGISTERED" && info.State != "VERIFYING") || unique && info.Generation <= 0 {
			return errors.New("fixture index entered an unexpected state")
		}
		build := map[string]int64{"expected_checkpoint": info.Checkpoint}
		if unique {
			build["expected_generation"] = info.Generation
		}
		if s := c.call(ctx, "index_build", http.MethodPost, path+"/build", owner, build, &info); s.err() != nil {
			return s.err()
		}
	}
	return errors.New("fixture index did not reach READY within its checkpoint budget")
}

func seedERP(ctx context.Context, c apiClient, root, token string) error {
	const calendarID = "calendar.office"
	for _, op := range []struct {
		path string
		body any
	}{
		{"/calendars/" + calendarID, map[string]any{"expected_revision": 0, "calendar": map[string]any{"id": calendarID, "version": "", "zone": "Asia/Kolkata", "working_days": []int{1, 2, 3, 4, 5}, "holidays": []string{"2026-10-02"}, "open_minute": 540, "close_minute": 1080, "fiscal_start_month": 4, "period_months": 1}}},
		{"/number-series/accounting.journal", map[string]any{"expected_revision": 0, "prefix": "JV/", "padding": 8, "reset": "never"}},
		{"/fx-rates", map[string]any{"source_currency": "USD", "target_currency": "INR", "rate": "83.1250", "source": "synthetic treasury", "effective_at": "2026-09-30T12:00:00Z"}},
		{"/accounting/settings", map[string]any{"expected_revision": 0, "base_currency": "INR", "journal_series": "accounting.journal", "calendar_id": calendarID}},
		{"/accounting/accounts/1100", map[string]any{"expected_revision": 0, "name": "Bank", "type": "asset", "postable": true, "active": true}},
		{"/accounting/accounts/4000", map[string]any{"expected_revision": 0, "name": "Sales", "type": "income", "postable": true, "active": true}},
		{"/accounting/accounts/1400", map[string]any{"expected_revision": 0, "name": "Stock", "type": "asset", "postable": true, "active": true}},
		{"/accounting/accounts/5000", map[string]any{"expected_revision": 0, "name": "COGS", "type": "expense", "postable": true, "active": true}},
		{"/accounting/accounts/5900", map[string]any{"expected_revision": 0, "name": "Adjustments", "type": "expense", "postable": true, "active": true}},
		{"/accounting/periods", map[string]string{"date": fixtureDate}},
		{"/inventory/locations/WH-A", map[string]any{"expected_revision": 0, "warehouse": "WH", "name": "Primary warehouse", "allow_negative": false, "active": true}},
		{"/inventory/items/SKU-A", map[string]any{"expected_revision": 0, "name": "Stock A", "uom": "pcs", "valuation": "average", "currency": "INR", "inventory_account": "1400", "cogs_account": "5000", "adjustment_account": "5900", "active": true}},
		{"/accounting/journals", journalBody()},
		{"/inventory/movements", movementBody("10000")},
	} {
		if s := c.call(ctx, "erp_setup", http.MethodPost, root+op.path, token, op.body, nil); s.err() != nil {
			return fmt.Errorf("%s: %w", op.path, s.err())
		}
	}
	return nil
}

func periodID(ctx context.Context, c apiClient, root, token string) (string, error) {
	var out struct {
		Periods []erpdb.Period `json:"periods"`
	}
	if s := c.call(ctx, "erp_period_check", http.MethodGet, root+"/erp/accounting/periods", token, nil, &out); s.err() != nil {
		return "", s.err()
	}
	for _, p := range out.Periods {
		if p.Start == fixtureDate && p.Status == "open" && tenant.ValidID(p.PeriodID) {
			return p.PeriodID, nil
		}
	}
	return "", errors.New("fixture accounting period unavailable")
}
