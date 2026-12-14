package data

import (
	"context"
	"fmt"
	"uuid"

	commonpb "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/common/v1"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/apiutil"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/batchh"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	pb "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/data/v1"
	"github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/data/v1/paladindatav1connect"
)

type BatchServer struct {
	paladindatav1connect.UnimplementedBatchServiceHandler
	H batchHandler
}

func NewBatchServer(h *batchh.Handler) *BatchServer { return &BatchServer{H: h} }

func (s *BatchServer) BatchDeleteObjects(ctx context.Context, req *pb.BatchDeleteObjectsRequest) (*pb.Operation, error) {
	m := req
	ctx, collection, err := collectionNameParts(ctx, m.GetParent())
	if err != nil {
		return nil, badName(err)
	}
	ids, err := resolveObjectIDs(ctx, m.GetSelector())
	if err != nil {
		return nil, badName(err)
	}
	opID, err := s.H.BatchDelete(ctx, batchh.BatchDeleteArgs{
		Collection: collection,
		ObjectIDs:  ids,
		Filter:     m.GetSelector().GetFilter(),
		Permanent:  m.GetPermanent(),
	})
	if err != nil {
		return nil, err
	}
	return &pb.Operation{
		Name:  submittedOperationName(ctx, opID),
		Type:  batchh.OpBatchDelete,
		State: commonpb.OperationState_OPERATION_STATE_PENDING,
	}, nil
}

func (s *BatchServer) BatchCopyObjects(ctx context.Context, req *pb.BatchCopyObjectsRequest) (*pb.Operation, error) {
	m := req
	ctx, srcOK, err := collectionNameParts(ctx, m.GetSourceParent())
	if err != nil {
		return nil, badName(fmt.Errorf("source: %w", err))
	}
	ctx, dstOK, err := collectionNameParts(ctx, m.GetDestinationCollection())
	if err != nil {
		return nil, badName(fmt.Errorf("destination: %w", err))
	}
	ids, err := resolveObjectIDs(ctx, m.GetSelector())
	if err != nil {
		return nil, badName(err)
	}
	opID, err := s.H.BatchCopy(ctx, batchh.BatchCopyArgs{
		SrcCollection: srcOK,
		DstCollection: dstOK,
		ObjectIDs:     ids,
		Filter:        m.GetSelector().GetFilter(),
		KeyPrefix:     m.GetDestinationKeyPrefix(),
	})
	if err != nil {
		return nil, err
	}
	return &pb.Operation{
		Name:  submittedOperationName(ctx, opID),
		Type:  batchh.OpBatchCopy,
		State: commonpb.OperationState_OPERATION_STATE_PENDING,
	}, nil
}

func (s *BatchServer) BatchRestoreObjects(ctx context.Context, req *pb.BatchRestoreObjectsRequest) (*pb.Operation, error) {
	m := req
	ctx, collection, err := collectionNameParts(ctx, m.GetParent())
	if err != nil {
		return nil, badName(err)
	}
	ids, err := resolveObjectIDs(ctx, m.GetSelector())
	if err != nil {
		return nil, badName(err)
	}
	opID, err := s.H.BatchRestoreObjects(ctx, batchh.BatchRestoreObjectsArgs{
		Collection: collection,
		ObjectIDs:  ids,
		Filter:     m.GetSelector().GetFilter(),
	})
	if err != nil {
		return nil, err
	}
	return &pb.Operation{
		Name:  submittedOperationName(ctx, opID),
		Type:  batchh.OpBatchRestoreObjects,
		State: commonpb.OperationState_OPERATION_STATE_PENDING,
	}, nil
}

func (s *BatchServer) BatchUpdateTags(ctx context.Context, req *pb.BatchUpdateTagsRequest) (*pb.Operation, error) {
	m := req
	ctx, collection, err := collectionNameParts(ctx, m.GetParent())
	if err != nil {
		return nil, badName(err)
	}
	ids, err := resolveObjectIDs(ctx, m.GetSelector())
	if err != nil {
		return nil, badName(err)
	}
	opID, err := s.H.BatchUpdateTags(ctx, batchh.BatchUpdateTagsArgs{
		Collection: collection,
		ObjectIDs:  ids,
		Filter:     m.GetSelector().GetFilter(),
		Tags:       m.GetTags(),
		Replace:    m.GetReplace(),
	})
	if err != nil {
		return nil, err
	}
	return &pb.Operation{
		Name:  submittedOperationName(ctx, opID),
		Type:  batchh.OpBatchUpdateTags,
		State: commonpb.OperationState_OPERATION_STATE_PENDING,
	}, nil
}

var _ paladindatav1connect.BatchServiceHandler = (*BatchServer)(nil)

// resolveObjectIDs decodes the explicit `names` part of an ObjectSelector
// into UUIDs. The CEL `filter` form is passed on as it is; the batch handler
// expands it when it accepts the batch.
func resolveObjectIDs(ctx context.Context, sel *pb.ObjectSelector) ([]uuid.UUID, error) {
	out := make([]uuid.UUID, 0, len(sel.GetNames()))
	for _, n := range sel.GetNames() {
		// Checked against the parent's tenant, which ctx already names.
		_, _, idStr, err := objectNameParts(ctx, n)
		if err != nil {
			return nil, err
		}
		// objectNameParts has parsed the id and returns it canonical, so it
		// cannot fail here; a check would be a branch no request can reach.
		out = append(out, uuid.MustParse(idStr))
	}
	return out, nil
}

// submittedOperationName is the name a batch's submitter reads its operation
// back by. The operation belongs to the tenant the request acted on, which for
// a platform admin running a batch on another tenant's collection is that
// tenant: the name then carries it, so GetOperation and CancelOperation find
// the row instead of looking in the admin's own tenant.
func submittedOperationName(ctx context.Context, opID uuid.UUID) string {
	tenant, err := auth.EffectiveTenant(ctx)
	if err != nil {
		return apiutil.OperationName(uuid.Nil(), uuid.Nil(), opID)
	}
	return operationNameFor(ctx, tenant, opID)
}
