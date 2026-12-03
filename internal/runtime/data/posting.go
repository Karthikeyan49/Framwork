package data

import (
	"context"
	"errors"
	"reflect"

	"github.com/Karthikeyan49/Framwork/internal/compiler"
	"github.com/Karthikeyan49/Framwork/internal/erp"
	"github.com/Karthikeyan49/Framwork/internal/erp/erpdb"
	"github.com/Karthikeyan49/Framwork/internal/metadata"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
)

// ErrPostingUnavailable is a posting whose number series, calendar or FX rate is
// not configured for the tenant. The command and every effect roll back.
var ErrPostingUnavailable = errors.New("posting configuration unavailable")

// Post is the ADR074 record command that assigns the post-time numbering and FX
// fields of an existing record. It carries no values.
const Post = "post"

// guardSystemValues keeps system-assigned values out of caller input. A create may
// send null; an update may echo the stored value unchanged (a full-record client
// round trip), and anything else is invalid.
func guardSystemValues(e compiler.Entity, input map[string]any, existing map[string]any) error {
	for _, f := range e.Fields {
		v, ok := input[f.ID]
		if !ok || !compiler.SystemAssigned(f) {
			continue
		}
		if existing == nil {
			if v != nil {
				return ErrInvalid
			}
			continue
		}
		normalized, err := fieldValue(f, v)
		if err != nil || !reflect.DeepEqual(normalized, existing[f.ID]) {
			return ErrInvalid
		}
	}
	return nil
}

// carrySystemValues makes an update keep the stored system-assigned values.
func carrySystemValues(e compiler.Entity, normalized, existing map[string]any) {
	for _, f := range e.Fields {
		if !compiler.SystemAssigned(f) {
			continue
		}
		if v, ok := existing[f.ID]; ok {
			normalized[f.ID] = v
		} else {
			delete(normalized, f.ID)
		}
	}
}

func hasNumbering(e compiler.Entity) bool {
	for _, f := range e.Fields {
		if f.Numbering != nil {
			return true
		}
	}
	return false
}

func postingError(err error) error {
	switch {
	case errors.Is(err, erpdb.ErrUnavailable), errors.Is(err, erpdb.ErrNotFound):
		return ErrPostingUnavailable
	case errors.Is(err, erpdb.ErrInvalid):
		return ErrInvalid
	}
	return err
}

func documentDate(field string, normalized map[string]any) (string, error) {
	if field == "" {
		return "", nil
	}
	date, ok := normalized[field].(string)
	if !ok {
		return "", ErrInvalid // a dated posting needs its document date
	}
	return date, nil
}

// assignPosting fills every empty numbering and FX field of the trigger in the
// caller's transaction, in field-ID order, and reports how many it assigned.
// Allocation holds the series period counter's row lock until the transaction
// ends; any later failure rolls the number back with the record.
func assignPosting(ctx context.Context, q postgres.Executor, s Scope, a tenant.Access, e compiler.Entity, id, on string, normalized map[string]any) (int, error) {
	assigned := 0
	for _, f := range e.Fields {
		if normalized[f.ID] != nil {
			continue
		}
		p := erpdb.Posting{Ctx: ctx, Q: q, Access: a, AppID: s.AppID(), DataRevision: s.DataRevision(), DataHash: s.DataHash(), EntityID: e.ID, RecordID: id, FieldID: f.ID, Operation: on}
		var err error
		switch {
		case f.Numbering != nil && f.Numbering.On == on:
			if p.DocumentDate, err = documentDate(f.Numbering.DateField, normalized); err != nil {
				return 0, err
			}
			var n erp.DocumentNumber
			if n, err = erpdb.Allocate(p, f.Numbering.Series); err != nil {
				return 0, postingError(err)
			}
			normalized[f.ID] = n.FinalNumber
		case f.FX != nil && f.FX.On == on:
			if p.DocumentDate, err = documentDate(f.FX.DateField, normalized); err != nil {
				return 0, err
			}
			source, ok := normalized[f.FX.SourceCurrencyField].(string)
			if !ok {
				return 0, ErrInvalid
			}
			if _, err = erp.Currency(source).MinorUnits(); err != nil {
				return 0, ErrInvalid
			}
			var rate erpdb.Rate
			if rate, err = erpdb.CaptureFX(p, erp.Currency(source), erp.Currency(f.FX.TargetCurrency)); err != nil {
				return 0, postingError(err)
			}
			value, err := metadata.NormalizeFieldValue(metadata.Field{Type: "decimal"}, rate.Rate)
			if err != nil {
				return 0, ErrInvalid
			}
			normalized[f.ID] = value
		default:
			continue
		}
		assigned++
	}
	return assigned, nil
}
