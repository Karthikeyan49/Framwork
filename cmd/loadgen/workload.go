package main

import (
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/erp/erpdb"
	"github.com/Karthikeyan49/Framwork/internal/runtime/data"
	"github.com/Karthikeyan49/Framwork/internal/runtime/workflow"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
)

// Weights apply to offered scenarios. Polling, approval, token-backed reads,
// movement reads and reservation release also report their own HTTP samples.
var mix = []struct {
	class  string
	weight int
}{
	{"record_query", 25}, {"record_command", 12}, {"aggregate", 7}, {"search", 8},
	{"import", 5}, {"workflow_create", 4}, {"document", 8}, {"service_exchange", 3},
	{"large_compile", 2}, {"member_count", 2}, {"erp_numbers", 3}, {"erp_fx", 3},
	{"erp_calendar", 3}, {"journal_list", 3}, {"journal_post", 3}, {"trial_balance", 1},
	{"ledger", 1}, {"stock", 2}, {"inventory_move", 3}, {"inventory_reserve", 2},
}

var followupClasses = []string{"workflow_status", "workflow_approve", "service_query", "inventory_movement_read", "inventory_release"}

type loadTenant struct {
	id, period, parent string
	tokens             []string
	service            serviceIdentity
}

type workload struct {
	c       apiClient
	tenants []loadTenant
}

func prepareWorkload(ctx context.Context, c apiClient, f fixture, key *rsa.PrivateKey) (workload, error) {
	if _, err := c.pool(ctx); err != nil {
		return workload{}, err
	}
	if s := c.call(ctx, "readiness", http.MethodGet, "/readyz", "", nil, nil); s.err() != nil {
		return workload{}, s.err()
	}
	w := workload{c: c, tenants: make([]loadTenant, f.Tenants)}
	for i := range w.tenants {
		t := &w.tenants[i]
		t.id, t.parent, t.tokens = f.tenant(i), f.parent(i), make([]string, f.Users)
		for u := range t.tokens {
			token, err := devToken(key, f.subject(i, u))
			if err != nil {
				return workload{}, err
			}
			t.tokens[u] = token
		}
		var err error
		t.period, err = periodID(ctx, c, tenantPath(t.id), t.tokens[0])
		if err != nil {
			return workload{}, fmt.Errorf("synthetic tenant %d preflight: %w", i, err)
		}
		if err = checkFixtureRows(ctx, c, *t, f.rows(i)); err != nil {
			return workload{}, fmt.Errorf("synthetic tenant %d preflight: %w", i, err)
		}
	}
	for i := range w.tenants {
		t := &w.tenants[i]
		service, err := c.service(ctx, tenantPath(t.id), t.tokens[0])
		if err != nil {
			return workload{}, fmt.Errorf("synthetic tenant %d principal setup: %w", i, err)
		}
		t.service = service
	}
	return w, nil
}

func checkFixtureRows(ctx context.Context, c apiClient, t loadTenant, records int) error {
	root := previewPath(tenantPath(t.id))
	for _, entity := range []struct {
		name string
		want int
	}{{"contact", records - records/5}, {"vendor", records / 5}} {
		q := data.Query{Projection: []string{"field." + entity.name + ".id"}, Limit: data.MaxPage,
			Aggregate: &data.Aggregate{Op: "count", Execution: data.SQLAggregateV1}}
		var page data.Page
		s := c.call(ctx, "fixture_count", http.MethodPost, root+"/entities/entity."+entity.name+"/query", t.tokens[0], q, &page)
		if s.failure != "" {
			return s.err()
		}
		if page.Aggregate == nil || page.Aggregate.Count != entity.want {
			return errors.New("record count differs from the requested fresh fixture")
		}
	}
	return nil
}

func values(key string) map[string]any {
	return map[string]any{"field.contact.name": "Synthetic " + key, "field.contact.status": "active", "field.contact.balance": map[string]string{"amount": "12.30", "currency": "USD"}, "field.contact.memo": "regional customer renewal"}
}

func command(op string) data.Command {
	key := newKey()
	return data.Command{Operation: op, Key: key, Values: values(key)}
}

func documentQuery(parent string) data.Query {
	return data.Query{Projection: []string{"field.contact.id", "field.contact.name"}, RequireComplete: true,
		Filter: &data.Filter{Op: "eq", Field: "field.contact.parent", Value: json.RawMessage(`"` + parent + `"`)}}
}

func journalBody() any {
	return map[string]any{"request_key": newKey(), "journal_date": fixtureDate, "description": "Synthetic sale", "post": true, "lines": []map[string]string{
		{"account": "1100", "side": "debit", "amount": "12.30", "currency": "USD"},
		{"account": "4000", "side": "credit", "amount": "12.30", "currency": "USD"},
	}}
}

func movementBody(qty string) map[string]any {
	return map[string]any{"request_key": newKey(), "movement_date": fixtureDate, "kind": "receipt", "item": "SKU-A", "location": "WH-A", "quantity": qty, "unit_cost": "4.25"}
}

type job struct {
	class                 string
	tenant, user, ordinal int
}

func (w workload) execute(ctx context.Context, j job, emit func(sample)) {
	t := w.tenants[j.tenant]
	token := t.tokens[j.user]
	root := tenantPath(t.id)
	entity, erp := contactPath(root), root+"/erp"
	get := func(path string) { emit(w.c.call(ctx, j.class, http.MethodGet, path, token, nil, nil)) }
	post := func(path string, body any) { emit(w.c.call(ctx, j.class, http.MethodPost, path, token, body, nil)) }
	switch j.class {
	case "record_query":
		if j.ordinal%4 == 0 {
			post(previewPath(root)+"/entities/entity.vendor/query", data.Query{Projection: []string{"field.vendor.name", "field.vendor.city"}, Limit: 25})
		} else {
			q := recordQuery()
			q.Filter = &data.Filter{Op: "eq", Field: "field.contact.status", Value: json.RawMessage(`"active"`)}
			post(entity+"/query", q)
		}
	case "record_command":
		c := command("create")
		if j.ordinal%4 == 0 {
			c.Values = map[string]any{"field.vendor.name": "Synthetic " + c.Key, "field.vendor.city": "Chennai"}
			post(previewPath(root)+"/entities/entity.vendor/commands", c)
		} else {
			post(entity+"/commands", c)
		}
	case "aggregate":
		q := recordQuery()
		q.Limit = data.MaxPage
		q.Aggregate = &data.Aggregate{Op: "sum", Field: "field.contact.balance", Execution: "SQL_V1"}
		if j.ordinal%2 == 0 {
			q.Aggregate = &data.Aggregate{Op: "count", Execution: "SQL_V1"}
		}
		post(entity+"/query", q)
	case "search":
		q := recordQuery()
		q.Search = &data.Search{Field: "field.contact.memo", Text: "orchid"}
		if j.ordinal%2 == 0 {
			q.Search.Text = "regional renewal"
		}
		post(entity+"/query", q)
	case "import":
		rows := make([]map[string]any, 5)
		for i := range rows {
			key := newKey()
			rows[i] = map[string]any{"command_key": key, "values": values(key)}
		}
		post(entity+"/imports", map[string]any{"rows": rows})
	case "workflow_create":
		w.review(ctx, t, emit)
	case "document":
		var page data.Page
		s := w.c.call(ctx, j.class, http.MethodPost, entity+"/query", token, documentQuery(t.parent), &page)
		if s.failure == "" && (len(page.Records) != 7 || page.Next != "") {
			s.failure = "response_shape"
		}
		emit(s)
	case "service_exchange":
		bearer, s := t.service.exchange(ctx, w.c, t.id)
		emit(s)
		if s.failure == "" {
			emit(w.c.call(ctx, "service_query", http.MethodPost, entity+"/query", bearer, recordQuery(), nil))
		}
	case "large_compile":
		get(root + "/metadata/" + largeApp + "/versions/1/compile")
	case "member_count":
		get(root + "/member-count")
	case "erp_numbers":
		get(erp + "/number-series/accounting.journal/numbers")
	case "erp_fx":
		post(erp+"/fx-rates/convert", map[string]string{"source_currency": "USD", "target_currency": "INR", "amount": "12.30", "at": fixtureDate + "T12:00:00Z"})
	case "erp_calendar":
		post(erp+"/calendars/calendar.office/evaluate", map[string]string{"operation": "is_working_day", "date": fixtureDate})
	case "journal_list":
		path := erp + "/accounting/journals"
		if j.ordinal%2 == 0 {
			path += "?status=posted"
		}
		get(path)
	case "journal_post":
		post(erp+"/accounting/journals", journalBody())
	case "trial_balance":
		get(erp + "/accounting/reports/trial-balance?period=" + t.period)
	case "ledger":
		get(erp + "/accounting/reports/ledger?account=1100&period=" + t.period)
	case "stock":
		get(erp + "/inventory/stock?item=SKU-A&location=WH-A")
	case "inventory_move":
		var m erpdb.Movement
		body := movementBody("1")
		if j.ordinal%2 == 0 {
			body["kind"] = "issue"
			delete(body, "unit_cost")
		}
		s := w.c.call(ctx, j.class, http.MethodPost, erp+"/inventory/movements", token, body, &m)
		emit(pointResult(s, m.MovementID))
		if s.failure == "" && tenant.ValidID(m.MovementID) {
			emit(w.c.call(ctx, "inventory_movement_read", http.MethodGet, erp+"/inventory/movements/"+m.MovementID, token, nil, nil))
		}
	case "inventory_reserve":
		var r erpdb.Reservation
		s := w.c.call(ctx, j.class, http.MethodPost, erp+"/inventory/reservations", token, map[string]string{
			"request_key": newKey(), "item": "SKU-A", "location": "WH-A", "quantity": "1", "expires_at": time.Now().UTC().Add(time.Hour).Format(time.RFC3339),
		}, &r)
		emit(pointResult(s, r.ReservationID))
		if s.failure == "" && tenant.ValidID(r.ReservationID) {
			emit(w.c.call(ctx, "inventory_release", http.MethodPost, erp+"/inventory/reservations/"+r.ReservationID+"/release", token, struct{}{}, nil))
		}
	}
}

func pointResult(s sample, id string) sample {
	if s.failure == "" && !tenant.ValidID(id) {
		s.failure = "response_shape"
	}
	return s
}

func (w workload) review(ctx context.Context, t loadTenant, emit func(sample)) string {
	root := tenantPath(t.id)
	c := command(data.CreateAndStart)
	c.WorkflowID = reviewWorkflow
	var record data.Record
	s := w.c.call(ctx, "workflow_create", http.MethodPost, contactPath(root)+"/commands", t.tokens[0], c, &record)
	s = pointResult(s, record.WorkflowInstanceID)
	emit(s)
	if s.failure != "" {
		return ""
	}
	path := previewPath(root) + "/workflows/" + reviewWorkflow + "/instances/" + record.WorkflowInstanceID
	poll, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-poll.Done():
			emit(sample{class: "workflow_approve", failure: "workflow_wait_timeout"})
			return ""
		case <-ticker.C:
		}
		var instance workflow.Instance
		s = w.c.call(poll, "workflow_status", http.MethodGet, path, t.tokens[1], nil, &instance)
		if s.failure == "" && instance.ID != record.WorkflowInstanceID {
			s.failure = "response_shape"
		}
		emit(s)
		if s.failure != "" {
			return ""
		}
		if instance.Status == "WAITING_APPROVAL" {
			signal := workflow.Signal{Operation: "approve", ExpectedVersion: instance.Version, StateID: instance.StateID, Key: newKey()}
			var decided workflow.Instance
			s = w.c.call(ctx, "workflow_approve", http.MethodPost, path+"/signals", t.tokens[1], signal, &decided)
			if s.failure == "" && (decided.ID != instance.ID || decided.Version != instance.Version+1 || decided.StateID != "state.done") {
				s.failure = "response_shape"
			}
			emit(s)
			if s.failure == "" {
				return record.ID
			}
			return ""
		}
		if instance.Status != "READY" && instance.Status != "RUNNING" {
			emit(sample{class: "workflow_approve", failure: "workflow_state"})
			return ""
		}
	}
}

func (w workload) checkWorkflow(ctx context.Context) error {
	var first string
	t := w.tenants[0]
	record := w.review(ctx, t, func(s sample) {
		if s.failure != "" && first == "" {
			first = s.class + ": " + s.failure
		}
	})
	if first != "" {
		return errors.New("workflow preflight: " + first)
	}
	var page data.Page
	q := data.Query{RecordID: record, Projection: []string{"field.contact.status"}, Limit: 1}
	s := w.c.call(ctx, "workflow_outcome_check", http.MethodPost, contactPath(tenantPath(t.id))+"/query", t.tokens[0], q, &page)
	if s.failure != "" || !tenant.ValidID(record) || len(page.Records) != 1 || page.Records[0].Values["field.contact.status"] != "approved" {
		return errors.New("workflow preflight could not confirm the approved record outcome")
	}
	return nil
}
