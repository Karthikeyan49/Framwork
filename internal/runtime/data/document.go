package data

import (
	"context"
	"database/sql"
	"errors"

	"github.com/Karthikeyan49/Framwork/internal/compiler"
	"github.com/Karthikeyan49/Framwork/internal/metadata"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
)

// Keep this in sync with the migration's 1001-row overflow sentinel.
const maxDocumentChildren = 1000

type documentReference struct {
	field    compiler.Field
	parentID string
}

func completeReference(child compiler.Entity, query Query) (documentReference, error) {
	f := query.Filter
	if f == nil || f.Op != "eq" || len(f.Args) != 0 ||
		query.RecordID != "" || query.After != "" || query.Sort != nil ||
		query.Join != nil || query.Search != nil || query.Aggregate != nil ||
		(query.Limit != 0 && query.Limit != maxDocumentChildren) {
		return documentReference{}, ErrInvalid
	}
	ref, ok := field(child, f.Field)
	if !ok || ref.CoreID || ref.Type != "reference" || ref.ReferenceTo == "" {
		return documentReference{}, ErrInvalid
	}
	value, err := metadata.DecodeJSON(f.Value)
	if err != nil {
		return documentReference{}, ErrInvalid
	}
	id, ok := value.(string)
	if !ok || !tenant.ValidID(id) {
		return documentReference{}, ErrInvalid
	}
	return documentReference{field: ref, parentID: id}, nil
}

func documentPredicateError(query Query, err error) error {
	if query.RequireComplete && errors.Is(err, ErrDenied) {
		return ErrDocumentIncomplete
	}
	return err
}

// Prove parent read access under normal RLS and current entity scope. Only the
// trusted owner header is needed for the exact row action decision.
func readableDocumentParent(ctx context.Context, q postgres.Executor, s Scope, a tenant.Access, ref documentReference, g Guard, resolve []ScopeResolver) error {
	parent, err := plan(s, a, ref.field.ReferenceTo)
	if err != nil {
		return err
	}
	r := Resource{EntityID: parent.ID}
	if err = g.check(ctx, "data.entity.read", r); err != nil {
		return err
	}
	scope, err := resolveScope(ctx, resolve, "data.read", r)
	if err != nil {
		return err
	}
	b := builder{args: append(base(s, a, parent.ID), ref.parentID)}
	n := 0
	predicate, err := scopeSQL(ctx, parent, scope, a, "r", &b, 0, &n)
	if err != nil {
		return err
	}
	err = q.QueryRowContext(ctx, `SELECT r.owner_user_id::text FROM runtime.read_records r WHERE `+recordWhere+
		` AND r.id=$6::uuid AND (`+predicate+`)`, b.args...).Scan(&r.OwnerID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	r.RecordID = ref.parentID
	return g.check(ctx, "data.row.read", r)
}

func countDocumentChildren(ctx context.Context, q postgres.Executor, s Scope, a tenant.Access, entity string, ref documentReference, where string, b builder) (int, error) {
	var visible, total int
	limit := b.bind(maxDocumentChildren + 1)
	err := q.QueryRowContext(ctx, `SELECT count(*) FROM (
		SELECT 1 FROM runtime.read_records r WHERE `+where+` LIMIT `+limit+`
	) visible_children`, b.args...).Scan(&visible)
	if err != nil {
		return 0, err
	}
	if visible > maxDocumentChildren {
		// This error follows only from rows under the caller's SQL visibility.
		return 0, ErrDocumentLimit
	}
	args := append(base(s, a, entity), ref.field.ID, ref.field.ReferenceTo, ref.parentID)
	err = q.QueryRowContext(ctx, `SELECT runtime.document_child_count_v1($1,$2,$3,$4,$5,$6,$7,$8)`, args...).Scan(&total)
	if err != nil {
		return 0, err
	}
	if visible != total {
		return 0, ErrDocumentIncomplete
	}
	return total, nil
}
