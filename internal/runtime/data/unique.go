package data

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/Karthikeyan49/Framwork/internal/compiler"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/policy"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
	"github.com/jackc/pgx/v5/pgconn"
)

type UniqueConstraint struct {
	NumericIndex
	Generation   int64  `json:"generation"`
	ConstraintID string `json:"constraint_id,omitempty"`
}

type uniqueDescriptor struct {
	UniqueConstraint
	fields []string
}

type uniqueFieldWitness struct {
	ID          string   `json:"id"`
	Type        string   `json:"type"`
	Currency    string   `json:"currency"`
	Required    bool     `json:"required"`
	EnumValues  []string `json:"enum_values"`
	ReferenceTo string   `json:"reference_to"`
}

func (w uniqueFieldWitness) matches(e compiler.Entity) bool {
	f, ok := field(e, w.ID)
	return ok && !f.CoreID && w.Type == f.Type && w.Currency == f.Currency &&
		w.Required == f.Required && w.ReferenceTo == f.ReferenceTo && slices.Equal(w.EnumValues, f.EnumValues)
}

func declaredUniqueFields(e compiler.Entity, id string) []string {
	for _, key := range e.Unique {
		if key.ID == id {
			return key.Fields
		}
	}
	if f, ok := field(e, id); ok && f.Unique && !f.CoreID {
		return []string{id}
	}
	return nil
}

// UniqueClaimConflict recognizes only the named PostgreSQL claim arbiter.
// The composite ID comes from the private claim writer, never the error detail.
func UniqueClaimConflict(err error) (string, bool) {
	var pg *pgconn.PgError
	if !errors.As(err, &pg) || pg.Code != "23505" || pg.SchemaName != "runtime" ||
		pg.TableName != "unique_claims" || pg.ConstraintName != "unique_claim_value" {
		return "", false
	}
	if strings.HasPrefix(pg.ColumnName, "unique.") {
		return pg.ColumnName, true
	}
	return "", true
}

// IntegrityReady is an advisory UI capability. Commands independently recheck
// the registry and database trigger; a true hint never authorizes a write.
func (Store) IntegrityReady(ctx context.Context, q postgres.Executor, s Scope, a tenant.Access) (bool, error) {
	for _, entity := range s.Program().IR().Entities {
		ids := make([]string, 0, len(entity.Unique))
		for _, key := range entity.Unique {
			ids = append(ids, key.ID)
		}
		for _, f := range entity.Fields {
			if f.Unique {
				ids = append(ids, f.ID)
			}
		}
		for _, id := range ids {
			x, err := uniqueConstraint(ctx, q, s, a, entity.ID, id)
			if errors.Is(err, ErrNotFound) {
				return false, nil
			}
			if err != nil {
				return false, err
			}
			if x.State != "READY" {
				return false, nil
			}
		}
	}
	return true, nil
}

func uniqueConstraint(ctx context.Context, q postgres.Executor, s Scope, a tenant.Access, entity, id string) (uniqueDescriptor, error) {
	e, err := plan(s, a, entity)
	if err != nil {
		return uniqueDescriptor{}, err
	}
	composite := strings.HasPrefix(id, "unique.")
	if f, ok := field(e, id); !composite && (!ok || f.CoreID) {
		return uniqueDescriptor{}, ErrInvalid
	}
	_, schema, err := compiler.Storage(s.Program())
	if err != nil {
		return uniqueDescriptor{}, ErrInvalid
	}
	var x uniqueDescriptor
	w := uniqueFieldWitness{ID: id}
	var enums, keyFields []byte
	err = q.QueryRowContext(ctx, `SELECT field_id,schema_hash,state,checkpoint,scanned_rows,verified_rows,generation,field_type,currency,required,enum_values,reference_to,key_fields FROM runtime.unique_constraints WHERE `+recordWhere+` AND field_id=$6`, append(base(s, a, entity), id)...).Scan(&x.FieldID, &x.SchemaHash, &x.State, &x.Checkpoint, &x.ScannedRows, &x.VerifiedRows, &x.Generation, &w.Type, &w.Currency, &w.Required, &enums, &w.ReferenceTo, &keyFields)
	if errors.Is(err, sql.ErrNoRows) {
		return x, ErrNotFound
	}
	if err != nil {
		return x, err
	}
	if x.SchemaHash != schema {
		return uniqueDescriptor{}, ErrUnavailable
	}
	if composite {
		var members []uniqueFieldWitness
		if json.Unmarshal(keyFields, &members) != nil || len(members) < 2 || len(members) > 4 {
			return uniqueDescriptor{}, ErrUnavailable
		}
		for _, member := range members {
			if !member.matches(e) || len(x.fields) > 0 && x.fields[len(x.fields)-1] >= member.ID {
				return uniqueDescriptor{}, ErrUnavailable
			}
			x.fields = append(x.fields, member.ID)
		}
		if declared := declaredUniqueFields(e, id); len(declared) != 0 && !slices.Equal(declared, x.fields) {
			return uniqueDescriptor{}, ErrBinding
		}
		x.ConstraintID = id
	} else if string(keyFields) != "[]" || json.Unmarshal(enums, &w.EnumValues) != nil || !w.matches(e) {
		return uniqueDescriptor{}, ErrUnavailable
	} else {
		x.fields = []string{id}
	}
	return x, nil
}

func (Store) UniqueConstraint(ctx context.Context, q postgres.Executor, s Scope, a tenant.Access, entity, id string) (UniqueConstraint, error) {
	x, err := uniqueConstraint(ctx, q, s, a, entity, id)
	return x.UniqueConstraint, err
}

func uniqueManagement(ctx context.Context, q postgres.Executor, s Scope, a tenant.Access, entity, id string) (string, error) {
	e, err := plan(s, a, entity)
	if err != nil {
		return "", err
	}
	if len(declaredUniqueFields(e, id)) == 0 {
		return "", ErrInvalid
	}
	_, schema, err := compiler.Storage(s.Program())
	if err != nil {
		return "", ErrInvalid
	}
	if err = lockBinding(ctx, q, s, a); err != nil {
		return "", err
	}
	return schema, nil
}

func (Store) RegisterUniqueConstraint(ctx context.Context, q postgres.Executor, s Scope, a tenant.Access, entity, id string, expected int64) (UniqueConstraint, error) {
	schema, err := uniqueManagement(ctx, q, s, a, entity, id)
	if err != nil {
		return UniqueConstraint{}, err
	}
	if expected < 0 || expected >= 1e9 {
		return UniqueConstraint{}, ErrInvalid
	}
	_, err = q.ExecContext(ctx, `SELECT runtime.register_unique_constraint($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, a.TenantID(), s.AppID(), s.DataRevision(), s.DataHash(), entity, id, schema, s.Revision(), s.Hash(), expected)
	if err != nil {
		return UniqueConstraint{}, err
	}
	return (Store{}).UniqueConstraint(ctx, q, s, a, entity, id)
}

func uniqueStep(ctx context.Context, q postgres.Executor, s Scope, a tenant.Access, entity, id string, gen, checkpoint int64, abort bool) (UniqueConstraint, error) {
	schema, err := uniqueManagement(ctx, q, s, a, entity, id)
	if err != nil {
		return UniqueConstraint{}, err
	}
	if gen < 1 || gen > 1e9 || checkpoint < 1 || checkpoint > 1e12 {
		return UniqueConstraint{}, ErrInvalid
	}
	query := `SELECT runtime.build_unique_constraint($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`
	if abort {
		query = `SELECT runtime.abort_unique_constraint($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`
	}
	_, err = q.ExecContext(ctx, query, a.TenantID(), s.AppID(), s.DataRevision(), s.DataHash(), entity, id, schema, s.Revision(), s.Hash(), gen, checkpoint)
	if err != nil {
		return UniqueConstraint{}, err
	}
	return (Store{}).UniqueConstraint(ctx, q, s, a, entity, id)
}
func (Store) BuildUniqueConstraint(ctx context.Context, q postgres.Executor, s Scope, a tenant.Access, entity, id string, gen, checkpoint int64) (UniqueConstraint, error) {
	return uniqueStep(ctx, q, s, a, entity, id, gen, checkpoint, false)
}
func (Store) AbortUniqueConstraint(ctx context.Context, q postgres.Executor, s Scope, a tenant.Access, entity, id string, gen, checkpoint int64) (UniqueConstraint, error) {
	return uniqueStep(ctx, q, s, a, entity, id, gen, checkpoint, true)
}

// Full-scope proof precedes all key lookups. Opaque policies cannot use conflict
// responses to infer hidden values, even for fresh values that would succeed.
func UniqueAuthority(ctx context.Context, q postgres.Executor, s Scope, a tenant.Access, engine policy.Engine, entity, id string, g Guard, resolve ...ScopeResolver) error {
	if !policy.SQLFieldActions(engine) {
		return ErrDenied
	}
	fields := []string{id}
	if strings.HasPrefix(id, "unique.") {
		e, err := plan(s, a, entity)
		if err != nil {
			return err
		}
		fields = declaredUniqueFields(e, id)
		if len(fields) == 0 {
			x, err := uniqueConstraint(ctx, q, s, a, entity, id)
			if err != nil {
				return err
			}
			fields = x.fields
		}
	}
	return uniqueAuthority(ctx, entity, fields, g, resolve)
}
func uniqueAuthority(ctx context.Context, entity string, fields []string, g Guard, resolve []ScopeResolver) error {
	for _, fid := range append([]string{""}, fields...) {
		for _, action := range []string{"data.read", "data.write"} {
			sc, err := resolveScope(ctx, resolve, action, Resource{EntityID: entity, FieldID: fid})
			if err != nil {
				return err
			}
			if !scopeAll(sc) {
				return ErrDenied
			}
			kind := "entity"
			if fid != "" {
				kind = "field"
			}
			if err = g.check(ctx, "data."+kind+"."+action[5:], Resource{EntityID: entity, FieldID: fid}); err != nil {
				return err
			}
		}
	}
	return nil
}

type uniquePolicyKey struct{}

func (st Store) CommandWithPolicy(ctx context.Context, q postgres.Executor, s Scope, a tenant.Access, entity string, c Command, engine policy.Engine, g Guard, resolve ...ScopeResolver) (Record, error) {
	ctx = context.WithValue(ctx, uniquePolicyKey{}, policy.SQLFieldActions(engine))
	return st.Command(ctx, q, s, a, entity, c, g, resolve...)
}

// CreateAndStartWithPolicy adds a trusted workflow start to a receipted create.
// The caller must roll back on any error, including a failed start or receipt.
// No start is invoked on replay.
func (Store) CreateAndStartWithPolicy(ctx context.Context, q postgres.Executor, s Scope, a tenant.Access, entity string, c Command, engine policy.Engine, start func(Record) (string, error), g Guard, resolve ...ScopeResolver) (Record, error) {
	if c.Operation != CreateAndStart || c.WorkflowID == "" || len(c.WorkflowID) > 160 || start == nil {
		return Record{}, ErrInvalid
	}
	ctx = context.WithValue(ctx, uniquePolicyKey{}, policy.SQLFieldActions(engine))
	return receiptedCommand(ctx, q, s, a, entity, c, start, g, resolve...)
}

func authorizeUniqueMutation(ctx context.Context, q postgres.Executor, s Scope, a tenant.Access, e compiler.Entity, id string, touched, proposed map[string]any, masked []string, g Guard, resolve []ScopeResolver) error {
	rows, err := q.QueryContext(ctx, `SELECT field_id FROM runtime.unique_constraints WHERE `+recordWhere+` AND state<>'ABORTED' ORDER BY field_id`, base(s, a, e.ID)...)
	if err != nil {
		return err
	}
	ids := []string{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, f := range e.Fields {
		if f.Unique && !slices.Contains(ids, f.ID) {
			return ErrBinding
		}
	}
	for _, key := range e.Unique {
		if !slices.Contains(ids, key.ID) {
			return ErrBinding
		}
	}
	claims := map[string]any{}
	var claimIDs []string
	composite := false
	for _, keyID := range ids {
		idx, err := uniqueConstraint(ctx, q, s, a, e.ID, keyID)
		if err != nil {
			return err
		}
		if idx.State != "READY" {
			return ErrBinding
		}
		fields := idx.fields
		claim, err := needsUniqueClaim(fields, touched, proposed, masked)
		if err != nil {
			return err
		}
		if !claim {
			continue
		}
		proof, _ := ctx.Value(uniquePolicyKey{}).(bool)
		if !proof {
			return ErrDenied
		}
		if err = uniqueAuthority(ctx, e.ID, fields, g, resolve); err != nil {
			return err
		}
		for _, fid := range fields {
			claims[fid] = proposed[fid]
		}
		claimIDs = append(claimIDs, keyID)
		composite = composite || idx.ConstraintID != ""
	}
	if len(claims) == 0 {
		return nil
	}
	raw, err := json.Marshal(claims)
	if err != nil {
		return err
	}
	args := []any{a.TenantID(), s.AppID(), s.DataRevision(), s.DataHash(), e.ID, id, string(raw)}
	if composite {
		_, err = q.ExecContext(ctx, `SELECT runtime.authorize_unique_key_set($1,$2,$3,$4,$5,$6,$7::jsonb,$8::text[])`, append(args, claimIDs)...)
	} else {
		_, err = q.ExecContext(ctx, `SELECT runtime.authorize_unique_write($1,$2,$3,$4,$5,$6,$7::jsonb)`, args...)
	}
	return err
}

// A patch uses the SQL-masked current row plus its normalized changes. Never
// infer a hidden member's nullness. A known null makes the entire key inapplicable.
func needsUniqueClaim(fields []string, touched, proposed map[string]any, masked []string) (bool, error) {
	changed, hidden := false, false
	for _, id := range fields {
		if _, ok := touched[id]; ok {
			changed = true
		} else if slices.Contains(masked, id) {
			hidden = true
			continue
		}
		if proposed[id] == nil {
			return false, nil
		}
	}
	if changed && hidden {
		return false, ErrDenied
	}
	return changed, nil
}
func clearUniqueMutation(ctx context.Context, q postgres.Executor) error {
	_, err := q.ExecContext(ctx, `SELECT runtime.clear_unique_write()`)
	return err
}

func uniqueReady(ctx context.Context, db *sql.DB) error {
	var valid bool
	err := db.QueryRowContext(ctx, `SELECT count(*)=4 AND bool_and(relrowsecurity AND relforcerowsecurity AND relowner='framework_schema_owner'::regrole AND NOT has_table_privilege(oid,'INSERT,UPDATE,DELETE,TRUNCATE,REFERENCES,TRIGGER') AND NOT has_any_column_privilege(oid,'INSERT,UPDATE,REFERENCES') AND (relname NOT IN('unique_claims','unique_write_context') OR NOT has_table_privilege(oid,'SELECT') AND NOT has_any_column_privilege(oid,'SELECT'))) FROM pg_class WHERE oid IN('runtime.unique_constraints'::regclass,'runtime.unique_claims'::regclass,'runtime.unique_constraint_history'::regclass,'control.unique_write_context'::regclass)`).Scan(&valid)
	if err != nil || !valid {
		return ErrUnavailable
	}
	err = db.QueryRowContext(ctx, `SELECT
 EXISTS(SELECT 1 FROM pg_constraint c JOIN pg_index i ON i.indexrelid=c.conindid WHERE c.conrelid='runtime.unique_claims'::regclass AND c.conname='unique_claim_value' AND c.contype='u' AND NOT c.condeferrable AND c.convalidated AND c.conkey=ARRAY[1,2,3,4,5,6,7,10]::smallint[] AND i.indisunique AND i.indisvalid AND i.indisready)
 AND EXISTS(SELECT 1 FROM pg_constraint WHERE conrelid='runtime.unique_constraints'::regclass AND conname='unique_constraint_key_shape' AND contype='c' AND convalidated)
 AND EXISTS(SELECT 1 FROM pg_index WHERE indrelid='runtime.unique_constraints'::regclass AND indexrelid=to_regclass('runtime.unique_constraints_active') AND indisvalid AND indisready AND pg_get_expr(indpred,indrelid)='(state <> ''ABORTED''::text)')
 AND (SELECT count(*)=5 AND bool_and(tgenabled='O') FROM pg_trigger WHERE (tgrelid,tgname) IN(('runtime.records'::regclass,'record_unique_claims'),('runtime.unique_constraints'::regclass,'retain_unique_constraints'),('runtime.unique_claims'::regclass,'retain_unique_claims'),('runtime.unique_constraint_history'::regclass,'immutable_unique_history'),('runtime.dataset_evolutions'::regclass,'dataset_unique_evolution')))
 AND (SELECT count(*)=3 AND bool_and(NOT polpermissive AND polroles=ARRAY['framework_worker'::regrole::oid] AND pg_get_expr(polqual,polrelid)='false' AND pg_get_expr(polwithcheck,polrelid)='false') FROM pg_policy WHERE polrelid IN('runtime.unique_constraints'::regclass,'runtime.unique_claims'::regclass,'runtime.unique_constraint_history'::regclass) AND polname='worker_no_generic')`).Scan(&valid)
	if err != nil || !valid {
		return ErrUnavailable
	}
	err = db.QueryRowContext(ctx, `SELECT count(*)=14 AND bool_and(p.proowner='framework_schema_owner'::regrole AND p.proconfig @> ARRAY['search_path=pg_catalog, pg_temp']
 AND p.provolatile=CASE WHEN p.proname IN('unique_key','unique_declarations','unique_constraint_key') THEN 'i'::"char" ELSE 'v'::"char" END
 AND p.prosecdef=(p.proname NOT IN('unique_key','unique_declarations','unique_constraint_key','unique_members_authorized','put_composite_unique_claim'))
 AND (p.proname<>'unique_key' OR p.proconfig @> ARRAY['TimeZone=UTC','DateStyle=ISO, YMD'])
 AND has_function_privilege(p.oid,'EXECUTE')=(p.proname IN('authorize_unique_write','authorize_unique_key_set','clear_unique_write','register_unique_constraint','build_unique_constraint','abort_unique_constraint'))
 AND NOT has_function_privilege('framework_worker',p.oid,'EXECUTE') AND NOT has_function_privilege('framework_dispatcher',p.oid,'EXECUTE')
 AND NOT EXISTS(SELECT 1 FROM aclexplode(coalesce(p.proacl,acldefault('f',p.proowner))) x WHERE x.grantee=0 AND x.privilege_type='EXECUTE')) FROM pg_proc p JOIN pg_namespace n ON n.oid=p.pronamespace WHERE n.nspname='runtime' AND p.proname IN('unique_key','unique_authorized','authorize_unique_write','clear_unique_write','register_unique_constraint','build_unique_constraint','abort_unique_constraint','maintain_unique_claims','fence_unique_evolution','unique_declarations','unique_constraint_key','unique_members_authorized','put_composite_unique_claim','authorize_unique_key_set')`).Scan(&valid)
	if err != nil || !valid {
		return ErrUnavailable
	}
	return nil
}
