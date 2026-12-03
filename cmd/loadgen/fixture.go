package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"regexp"
	"time"

	"github.com/Karthikeyan49/Framwork/internal/audit"
	"github.com/Karthikeyan49/Framwork/internal/compiler"
	"github.com/Karthikeyan49/Framwork/internal/identity"
	"github.com/Karthikeyan49/Framwork/internal/metadata"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/runtime/workflow"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
	"github.com/jackc/pgx/v5"
)

const issuer = "http://localhost:8080/dev-issuer"
const audience = "framework-api"
const dataApp = "app.load"
const largeApp = "app.load_large"
const reviewWorkflow = "workflow.contact.review"
const constraint = "unique.contact.name_status"
const fixtureDate = "2026-10-01"

var fixtureDatabase = regexp.MustCompile(`^m18_load_[a-z0-9_]{1,40}$`)

type fixture struct {
	Seed    int64 `json:"seed"`
	Tenants int   `json:"tenants"`
	Users   int   `json:"users_per_tenant"`
	Records int   `json:"seed_records"`
}

func (f fixture) valid() bool {
	return f.Tenants >= 1 && f.Tenants <= 100 && f.Users >= 2 && f.Users <= 20 &&
		f.Records >= 20*f.Tenants && f.Records <= 2_000_000 && (f.Records+f.Tenants-1)/f.Tenants <= 100_000
}

func fixtureID(label string) string {
	s := sha256.Sum256([]byte(label))
	s[6] = s[6]&15 | 0x40
	s[8] = s[8]&63 | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", s[:4], s[4:6], s[6:8], s[8:10], s[10:16])
}

func (f fixture) tenant(i int) string { return fixtureID(fmt.Sprintf("m18/%d/tenant/%d", f.Seed, i)) }
func (f fixture) subject(i, u int) string {
	return fmt.Sprintf("m18-%d-tenant-%d-user-%d", f.Seed, i, u)
}
func (f fixture) parent(i int) string { return fixtureID(f.tenant(i) + "/parent") }
func (f fixture) rows(i int) int {
	n := f.Records / f.Tenants
	if i < f.Records%f.Tenants {
		n++
	}
	return n
}

func application(appID string, large bool) metadata.Document {
	const schema = metadata.LargeApplicationSchemaVersion
	const namespace = "load.synthetic"
	doc := metadata.Document{AppID: appID, SchemaVersion: schema, Namespace: namespace}
	definition := func(id, kind string) metadata.Definition {
		return metadata.Definition{ID: id, Kind: kind, Label: id, SchemaVersion: schema, Namespace: namespace}
	}
	addEntity := func(name string, extra ...metadata.Definition) {
		id := "entity." + name
		entity := definition(id, "entity")
		primary := definition("field."+name+".id", "field")
		primary.Field = &metadata.Field{EntityRef: id, Type: "string", Required: true}
		entity.Entity = &metadata.Entity{Fields: []string{primary.ID}}
		for _, field := range extra {
			field.Field.EntityRef = id
			entity.Entity.Fields = append(entity.Entity.Fields, field.ID)
		}
		if name == "contact" {
			entity.Entity.Unique = []metadata.CompositeUnique{{ID: constraint, Fields: []string{"field.contact.name", "field.contact.status"}}}
		}
		doc.Definitions = append(doc.Definitions, entity, primary)
		doc.Definitions = append(doc.Definitions, extra...)
	}
	field := func(id, kind string) metadata.Definition {
		d := definition("field."+id, "field")
		d.Field = &metadata.Field{Type: kind}
		return d
	}
	name, status := field("contact.name", "string"), field("contact.status", "enum")
	name.Field.Required, status.Field.Required = true, true
	status.Field.EnumValues = []string{"active", "inactive", "approved", "rejected"}
	parent := field("contact.parent", "reference")
	parent.Field.ReferenceTo = "entity.contact"
	balance := field("contact.balance", "money")
	balance.Field.Currency = "USD"
	addEntity("contact", name, status, parent, balance, field("contact.memo", "string"))
	addEntity("vendor", field("vendor.name", "string"), field("vendor.city", "string"))
	relationship := definition("relationship.contact.parent", "relationship")
	relationship.Relationship = &metadata.Relationship{FromEntity: "entity.contact", ToEntity: "entity.contact", FromField: parent.ID, ToField: "field.contact.id", Cardinality: "many_to_one"}
	doc.Definitions = append(doc.Definitions, relationship)
	review := definition(reviewWorkflow, "workflow")
	review.Workflow = &metadata.Workflow{DSLVersion: workflow.TenantRoleVersion, Version: "1.0.0", EntityRef: "entity.contact", Trigger: "manual", StartOn: "create", TimeoutMS: 300000, InitialState: "state.start", States: []metadata.WorkflowState{
		{ID: "state.start", Type: "start", Transitions: []metadata.Transition{{To: "state.approval"}}},
		{ID: "state.approval", Type: "approval", ApprovalRoles: []string{"admin"}, ApprovalTimeoutMS: 120000, Transitions: []metadata.Transition{{To: "state.done", On: "approved"}, {To: "state.failed", On: "rejected"}}, Outcomes: map[string]metadata.ApprovalOutcome{
			"approved": {Set: map[string]metadata.OutcomeValue{status.ID: {Source: "literal", Value: json.RawMessage(`"approved"`)}}},
			"rejected": {Set: map[string]metadata.OutcomeValue{status.ID: {Source: "literal", Value: json.RawMessage(`"rejected"`)}}},
		}},
		{ID: "state.done", Type: "complete", Transitions: []metadata.Transition{}},
		{ID: "state.failed", Type: "failed", Transitions: []metadata.Transition{}},
	}}
	doc.Definitions = append(doc.Definitions, review)
	if large {
		for i := 0; len(doc.Definitions) < 2000; i++ {
			name := fmt.Sprintf("catalog_%03d", i)
			fields := make([]metadata.Definition, 0, 30)
			for j := 0; j < 30 && len(doc.Definitions)+len(fields)+2 < 2000; j++ {
				fields = append(fields, field(fmt.Sprintf("%s.attribute_%02d", name, j), "string"))
			}
			addEntity(name, fields...)
		}
	}
	return doc
}

func fixtureSource(appID string, large bool) (metadata.Source, string, error) {
	v, err := metadata.NewValidator()
	if err != nil {
		return metadata.Source{}, "", err
	}
	b, err := json.Marshal(application(appID, large))
	if err != nil {
		return metadata.Source{}, "", err
	}
	source, err := v.Parse(b)
	if err != nil {
		return metadata.Source{}, "", err
	}
	program, diagnostics := compiler.Compile(source, compiler.PlatformCatalog())
	if !program.Valid() {
		return metadata.Source{}, "", fmt.Errorf("synthetic application does not compile: %v", diagnostics)
	}
	return source, program.Hash(), nil
}

// Validate the parsed driver configuration (including fallbacks and startup
// parameters) as well as the identity PostgreSQL actually reports.
func fixtureTarget(raw, database, role string) bool {
	c, err := pgx.ParseConfig(raw)
	if err != nil || c.User != role || c.Database != database || !fixtureDatabase.MatchString(database) || len(c.RuntimeParams) != 0 {
		return false
	}
	if !net.ParseIP(c.Host).IsLoopback() {
		return false
	}
	for _, fallback := range c.Fallbacks {
		if fallback.Host != c.Host || fallback.Port != c.Port {
			return false
		}
	}
	return true
}

func verifyConnection(ctx context.Context, db *sql.DB, database, role string) error {
	var matches bool
	err := db.QueryRowContext(ctx, `SELECT current_database()=$1 AND session_user=$2 AND current_user=$2 AND inet_server_addr() IS NOT NULL`, database, role).Scan(&matches)
	if err != nil || !matches {
		return errors.New("connected PostgreSQL database or role does not match the disposable target")
	}
	return nil
}

func seedDB(ctx context.Context, f fixture, database string) error {
	if env := os.Getenv("APP_ENV"); env != "development" && env != "test" {
		return errors.New("fixture seeding requires APP_ENV=development or test")
	}
	op, runtime := os.Getenv("MIGRATION_DATABASE_URL"), os.Getenv("DATABASE_URL")
	if !fixtureTarget(op, database, "framework_migrator") || !fixtureTarget(runtime, database, "framework_app") {
		return errors.New("fixture seeding requires explicit matching loopback PostgreSQL targets")
	}
	operatorConfig, _ := pgx.ParseConfig(op)
	runtimeConfig, _ := pgx.ParseConfig(runtime)
	if operatorConfig.Host != runtimeConfig.Host || operatorConfig.Port != runtimeConfig.Port {
		return errors.New("fixture database credentials must point at the same PostgreSQL instance")
	}

	operator, err := postgres.Open(op)
	if err != nil {
		return err
	}
	defer operator.Close()
	db, err := postgres.Open(runtime)
	if err != nil {
		return err
	}
	defer db.Close()
	if err = verifyConnection(ctx, operator, database, "framework_migrator"); err != nil {
		return err
	}
	if err = verifyConnection(ctx, db, database, "framework_app"); err != nil {
		return err
	}
	_, hash, err := fixtureSource(dataApp, false)
	if err != nil {
		return err
	}
	tx, err := operator.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("fixture transaction unavailable")
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `LOCK TABLE iam.tenants IN SHARE ROW EXCLUSIVE MODE NOWAIT`); err != nil {
		return errors.New("fixture database is in use or another seed is running")
	}
	var occupied bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM iam.tenants)`).Scan(&occupied); err != nil || occupied {
		return errors.New("fixture seed requires an empty migrated database")
	}
	for i := range f.Tenants {
		if err := seedTenant(ctx, tx, f, i, hash); err != nil {
			return fmt.Errorf("synthetic tenant %d: %w", i, err)
		}
	}
	if tx.Commit() != nil {
		return errors.New("fixture commit outcome unconfirmed; inspect the disposable database before repeating")
	}
	if _, err = operator.ExecContext(ctx, `ANALYZE runtime.records`); err != nil {
		return errors.New("fixtures committed but statistics could not be refreshed")
	}
	return nil
}

func seedTenant(ctx context.Context, tx *sql.Tx, f fixture, i int, hash string) error {
	tenantID := f.tenant(i)
	users := make([]string, f.Users)
	for u := range users {
		user, err := (identity.Store{}).Provision(ctx, tx, issuer, f.subject(i, u), fmt.Sprintf("Synthetic operator %d", u), true)
		role := "admin"
		if u == 0 {
			role = "owner"
		}
		if err != nil || (tenant.Store{}).Provision(ctx, tx, tenantID, fmt.Sprintf("Synthetic workspace %d", i), user, role, true) != nil {
			return errors.New("identity provisioning failed")
		}
		if (audit.Postgres{}).Append(ctx, tx, audit.Entry{TenantID: tenantID, Action: "operator.provision", Resource: user, Allow: true, PolicyVersion: "operator-m1-v1", RequestID: "m18-load-fixture"}) != nil {
			return errors.New("fixture provisioning evidence failed")
		}
		users[u] = user
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO runtime.record_sets(tenant_id,app_id,metadata_revision,ir_hash) VALUES($1,$2,1,$3)`, tenantID, dataApp, hash); err != nil {
		return errors.New("fixture record set unavailable")
	}
	// The fixed JSONB fixtures use the same data shapes as command writes. Record
	// IDs and distribution are reproducible, and every tenant has a populated document.
	_, err := tx.ExecContext(ctx, `INSERT INTO runtime.records(tenant_id,app_id,metadata_revision,ir_hash,entity_id,id,custom_data,created_by,updated_by,owner_user_id)
	 SELECT $1::uuid,$2,1,$3,CASE WHEN n%5=0 THEN 'entity.vendor' ELSE 'entity.contact' END,
	 CASE WHEN n=1 THEN $4::uuid ELSE md5($1::text||'/record/'||n)::uuid END,
	 CASE WHEN n%5=0 THEN jsonb_build_object('field.vendor.name','Supplier '||n,'field.vendor.city',(ARRAY['Chennai','Pune','Delhi'])[1+n%3])
	 ELSE jsonb_build_object('field.contact.name','Customer '||n,'field.contact.status',CASE WHEN n%3=0 THEN 'inactive' ELSE 'active' END,
	 'field.contact.parent',CASE WHEN n BETWEEN 2 AND 10 THEN $4::text END,
	 'field.contact.balance',jsonb_build_object('amount',(n%3000)::text||'.25','currency','USD'),
	 'field.contact.memo',CASE WHEN n%100=1 THEN 'orchid wholesale priority renewal' ELSE 'regional wholesale quarterly renewal' END) END,
	 (($5::text[])[1+n%cardinality($5::text[])])::uuid,(($5::text[])[1+n%cardinality($5::text[])])::uuid,(($5::text[])[1+n%cardinality($5::text[])])::uuid
	 FROM generate_series(1,$6::int) n`, tenantID, dataApp, hash, f.parent(i), users, f.rows(i))
	if err != nil {
		return errors.New("bulk fixture insert failed")
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO runtime.record_links(tenant_id,app_id,metadata_revision,ir_hash,entity_id,id,field_id,target_entity,target_id)
	 SELECT $1::uuid,$2,1,$3,'entity.contact',md5($1::text||'/record/'||n)::uuid,'field.contact.parent','entity.contact',$4::uuid
	 FROM generate_series(2,10) n WHERE n%5<>0`, tenantID, dataApp, hash, f.parent(i)); err != nil {
		return errors.New("fixture document links unavailable")
	}
	return nil
}

func probeFixtureDB(ctx context.Context, raw, database string) error {
	if !fixtureTarget(raw, database, "framework_app") {
		return errors.New("load API requires the explicit loopback fixture target")
	}
	db, err := postgres.Open(raw)
	if err != nil {
		return err
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return verifyConnection(ctx, db, database, "framework_app")
}
