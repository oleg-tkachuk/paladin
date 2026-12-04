package batchh

import (
	"context"
	"fmt"
	"uuid"

	"connectrpc.com/connect/v2"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	"github.com/oleg-tkachuk/paladin/backend/internal/filter/cel"
	"github.com/oleg-tkachuk/paladin/backend/internal/rpcerr"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
)

// fieldSelected is the log field a selection's size is recorded under.
const fieldSelected = "selected"

// selectPageSize is how many objects one read of a filter selection asks the
// store for.
const selectPageSize = 1000

// The refusals a selection answers with.
const (
	msgSelectorExclusive = "selector: names and filter are exclusive"
	msgSelectsNothing    = "selector selects no objects"
)

// selected resolves a batch's selection — the objects it names, ids, or those
// of its collection filter selects; not both — into the ids a batch acts on, at most maxBatchSize.
//
// A filter is expanded here, when the batch is accepted, into the objects of
// collection in state that match it now: a snapshot, which the operation then
// acts on as if the caller had named them. state is the one a batch can act
// on — AVAILABLE for a delete, copy or tag update, DELETED for a restore — so
// a selection does not spend the cap on objects every one of whose rows the
// worker would refuse. The store reads the selection with the same pushdown
// and authoritative CEL pass a listing uses.
//
// Callers authorize the collection first: a filter is a scan, and an
// unauthorized caller must not get one.
func (h *Handler) selected(ctx context.Context, op string, tenantID uuid.UUID, collection string, ids []uuid.UUID, filter string, state statemachine.State) ([]uuid.UUID, error) {
	if filter != "" {
		if len(ids) > 0 {
			return nil, connect.NewError(connect.CodeInvalidArgument, msgSelectorExclusive)
		}
		var err error
		if ids, err = h.selectByFilter(ctx, op, tenantID, collection, filter, state); err != nil {
			return nil, err
		}
	}
	if len(ids) == 0 {
		return nil, connect.NewError(connect.CodeInvalidArgument, msgSelectsNothing)
	}
	if len(ids) > maxBatchSize {
		return nil, tooLarge(len(ids))
	}
	return ids, nil
}

// tooLarge refuses a selection of n objects, more than one batch takes.
func tooLarge(n int) error {
	return connect.Errorf(connect.CodeInvalidArgument, "batch too large: %d > %d", n, maxBatchSize)
}

// selectByFilter is the ids of collection's objects in state that filter
// selects, read a page at a time until the store has none left or the
// selection is larger than a batch takes.
func (h *Handler) selectByFilter(ctx context.Context, op string, tenantID uuid.UUID, collection, filter string, state statemachine.State) ([]uuid.UUID, error) {
	if _, err := h.cel.Compile(cel.ObjectSchema, filter); err != nil {
		return nil, rpcerr.New(connect.CodeInvalidArgument, fmt.Errorf("selector filter: %w", err))
	}
	scoped := fmt.Sprintf("(%s) && state == %q", filter, string(state))
	prog, err := h.cel.Compile(cel.ObjectSchema, scoped)
	if err != nil {
		return nil, rpcerr.New(connect.CodeInvalidArgument, fmt.Errorf("selector filter: %w", err))
	}
	if h.objects == nil {
		h.log.Error(msgNoObjectFinder, bindingFields(tenantID, collection)...)
		return nil, wiringFault()
	}
	var ids []uuid.UUID
	token := ""
	for {
		page, next, err := h.objects.ListObjects(ctx, objecth.ListObjectsArgs{
			TenantID: tenantID, Collection: collection, PageSize: selectPageSize, PageToken: token,
			CompiledCEL: prog, Filter: scoped,
		})
		if err != nil {
			h.log.Error("batch selection not read", zap.String(fieldOpType, op),
				zap.String(fieldTenantID, tenantID.String()), zap.String(fieldCollection, collection), zap.Error(err))
			return nil, rpcerr.New(connect.CodeInternal, fmt.Errorf("batch selection: %w", err))
		}
		for _, o := range page {
			ids = append(ids, o.ObjectID)
		}
		if len(ids) > maxBatchSize {
			h.log.Warn("batch selection too large", zap.String(fieldOpType, op),
				zap.String(fieldTenantID, tenantID.String()), zap.String(fieldCollection, collection))
			return nil, tooLarge(len(ids))
		}
		if next == "" {
			break
		}
		token = next
	}
	h.log.Debug("batch selection read", zap.String(fieldOpType, op),
		zap.String(fieldTenantID, tenantID.String()), zap.String(fieldCollection, collection), zap.Int(fieldSelected, len(ids)))
	return ids, nil
}
