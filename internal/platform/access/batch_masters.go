package access

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/Karthikeyan49/Framwork/internal/erp/accounting"
	"github.com/Karthikeyan49/Framwork/internal/erp/erpdb"
	"github.com/Karthikeyan49/Framwork/internal/erp/inventory"
	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/runtime/data"
)

type batchMasterUndo struct {
	Account           *accounting.Account `json:"account,omitempty"`
	Item              *erpdb.ItemRecord   `json:"item,omitempty"`
	Location          *inventory.Location `json:"location,omitempty"`
	RequireUnused     bool                `json:"require_unused,omitempty"`
	RequireNoChildren bool                `json:"require_no_children,omitempty"`
}

type batchMasterKey struct{ kind, code string }

func batchMasterPattern(kind string) string {
	switch kind {
	case "account":
		return accAccountPut
	case "item":
		return invItemPut
	case "location":
		return invLocationPut
	}
	return ""
}

func (x *batchExecutor) applyMaster(ctx context.Context, result *batchResult, step batchStep) (string, error) {
	pattern := batchMasterPattern(result.Kind)
	if !x.authorizeERP(ctx, pattern) {
		return "", data.ErrDenied
	}
	in := step.masterInput()
	if in.ExpectedRevision == nil {
		return "", errBatchRequest
	}
	expected := *in.ExpectedRevision
	if expected < 0 {
		return pattern, erpdb.ErrInvalid
	}
	result.MasterCode, result.MasterCreated = in.Code, expected == 0
	store := erpdb.Store{}
	var undo batchMasterUndo
	switch result.Kind {
	case "account":
		account := step.Account.account(in.Code)
		if expected > 0 {
			before, err := store.Account(ctx, x.q, x.access, in.Code)
			if err != nil {
				return pattern, err
			}
			undo.Account = &before.Account
			undo.RequireUnused = before.Currency != account.Currency
			undo.RequireNoChildren = before.Postable && !account.Postable
		}
		after, err := store.PutAccount(ctx, x.q, x.access, account, expected)
		if err != nil {
			return pattern, err
		}
		result.MasterRevision = after.Revision
	case "item":
		active := true
		var before erpdb.ItemRecord
		if expected > 0 {
			var err error
			before, err = store.Item(ctx, x.q, x.access, in.Code)
			if err != nil {
				return pattern, err
			}
			undo.Item, active = &before, before.Active
		}
		item := step.Item.item(in.Code, active)
		undo.RequireUnused = expected > 0 && (before.Currency != item.Currency || before.Valuation != item.Valuation)
		after, err := store.PutItem(ctx, x.q, x.access, item, step.Item.Reference, expected)
		if err != nil {
			return pattern, err
		}
		result.MasterRevision = after.Revision
	case "location":
		if expected > 0 {
			before, err := store.Location(ctx, x.q, x.access, in.Code)
			if errors.Is(err, erpdb.ErrNotFound) {
				return pattern, erpdb.ErrConflict
			}
			if err != nil {
				return pattern, err
			}
			undo.Location = &before.Location
		}
		after, err := store.PutLocation(ctx, x.q, x.access, step.Location.location(in.Code), expected)
		if err != nil {
			return pattern, err
		}
		result.MasterRevision = after.Revision
	}
	event := "created"
	if expected > 0 {
		var err error
		result.Undo, err = json.Marshal(undo)
		if err != nil {
			return pattern, err
		}
		event = "updated"
	}
	return pattern, x.saveMaster(ctx, *result, event)
}

func (s batchStep) masterInput() batchMasterInput {
	if s.Account != nil {
		return s.Account.batchMasterInput
	}
	if s.Item != nil {
		return s.Item.batchMasterInput
	}
	return s.Location.batchMasterInput
}

func (x *batchExecutor) reverseMaster(ctx context.Context, original batchResult) (string, error) {
	pattern := batchMasterPattern(original.Kind)
	if !x.authorizeERP(ctx, pattern) {
		return "", data.ErrDenied
	}
	key := batchMasterKey{kind: original.Kind, code: original.MasterCode}
	expected := original.MasterRevision
	if version := x.masterRevisions[key]; version != 0 {
		expected = version
	}
	store := erpdb.Store{}
	result := batchResult{Index: original.Index, Kind: key.kind, MasterCode: key.code}
	var undo batchMasterUndo
	if !original.MasterCreated && exactBatchBody(original.Undo, &undo) != nil {
		return pattern, postgres.ErrUnavailable
	}
	switch key.kind {
	case "account":
		if original.MasterCreated {
			before, err := store.Account(ctx, x.q, x.access, key.code)
			if err != nil {
				return pattern, err
			}
			before.Active = false
			undo.Account = &before.Account
		}
		if undo.Account == nil || undo.Account.Code != key.code {
			return pattern, postgres.ErrUnavailable
		}
		after, err := store.PutAccount(ctx, x.q, x.access, *undo.Account, expected)
		if err != nil {
			return pattern, err
		}
		result.MasterRevision = after.Revision
	case "item":
		if original.MasterCreated {
			before, err := store.Item(ctx, x.q, x.access, key.code)
			if err != nil {
				return pattern, err
			}
			before.Active = false
			undo.Item = &before
		}
		if undo.Item == nil || undo.Item.Code != key.code {
			return pattern, postgres.ErrUnavailable
		}
		after, err := store.RestoreBatchItem(ctx, x.q, x.access, *undo.Item, expected)
		if err != nil {
			return pattern, err
		}
		result.MasterRevision = after.Revision
	case "location":
		if original.MasterCreated {
			before, err := store.Location(ctx, x.q, x.access, key.code)
			if err != nil {
				return pattern, err
			}
			before.Active = false
			undo.Location = &before.Location
		}
		if undo.Location == nil || undo.Location.Code != key.code {
			return pattern, postgres.ErrUnavailable
		}
		after, err := store.PutLocation(ctx, x.q, x.access, *undo.Location, expected)
		if err != nil {
			return pattern, err
		}
		result.MasterRevision = after.Revision
	}
	x.masterRevisions[key] = result.MasterRevision
	event := "restored"
	if original.MasterCreated {
		event = "deactivated"
	}
	if err := x.saveMaster(ctx, result, event); err != nil {
		return pattern, err
	}
	return pattern, writeBatchResult(ctx, x.q, x.access, x.base.State.CommandBatchID, result)
}

func (x *batchExecutor) saveMaster(ctx context.Context, result batchResult, event string) error {
	x.evidence.State.ERPObject, x.evidence.State.ERPRevision = result.MasterCode, result.MasterRevision
	if err := x.api.Audit.Append(ctx, x.q, x.evidence); err != nil {
		return err
	}
	return batchEvent(ctx, x.q, x.access, x.base.State.CommandBatchID, result.Index,
		"erp."+result.Kind+"."+event, "", result.MasterCode)
}
