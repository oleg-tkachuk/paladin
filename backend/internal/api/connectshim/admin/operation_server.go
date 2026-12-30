package admin

import (
	"context"
	"errors"
	"fmt"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/apiutil"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/connectshim/convx"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/safecast"
	commonpb "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/common/v1"

	"connectrpc.com/connect/v2"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/operationh"
	"github.com/oleg-tkachuk/paladin/backend/internal/rpcerr"
	pb "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/admin/v1"
	"github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/admin/v1/paladinadminv1connect"
)

type OperationServer struct {
	paladinadminv1connect.UnimplementedPlatformOperationServiceHandler
	H operationHandler
}

func NewOperationServer(h *operationh.Handler) *OperationServer { return &OperationServer{H: h} }

func (s *OperationServer) GetOperation(ctx context.Context, req *pb.GetOperationRequest) (*pb.Operation, error) {
	ctx, id, err := operationName(ctx, req.GetName())
	if err != nil {
		return nil, err
	}
	op, err := s.H.GetOperation(ctx, id)
	if err != nil {
		return nil, err
	}
	out := operationToProto(op)
	nameForCaller(ctx, out, op)
	return out, nil
}

func (s *OperationServer) ListOperations(ctx context.Context, req *pb.ListOperationsRequest) (*pb.ListOperationsResponse, error) {
	m := req
	in := operationh.ListInput{
		PageSize:         m.GetPage().GetPageSize(),
		PageToken:        m.GetPage().GetPageToken(),
		Filter:           m.GetFilter(),
		NewestFirst:      m.GetSortOrder() == commonpb.SortOrder_SORT_ORDER_DESC,
		Mine:             m.GetMine(),
		IncludeDismissed: m.GetIncludeDismissed(),
		Facets:           convx.OperationFacetsFromProto(m.GetFacets()),
		AllTenants:       m.GetAllTenants(),
	}
	if id := m.GetTenantId(); id != "" {
		tenant, err := uuid.Parse(id)
		if err != nil {
			return nil, rpcerr.New(connect.CodeInvalidArgument, fmt.Errorf("tenant_id: %w", err))
		}
		in.TenantID = tenant
	}
	list, next, err := s.H.ListOperations(ctx, in)
	if err != nil {
		return nil, err
	}
	out := &pb.ListOperationsResponse{Page: convx.PageResponseProto(next)}
	for i := range list {
		op := operationToProto(&list[i])
		nameForCaller(ctx, op, &list[i])
		out.Operations = append(out.Operations, op)
	}
	// Counted with the first page only: a later page is the same listing.
	if m.GetCountFacets() && in.PageToken == "" {
		counts, err := s.H.CountOperationFacets(ctx, in)
		if err != nil {
			return nil, err
		}
		out.FacetCounts = convx.FacetCountsToProto(counts)
	}
	return out, nil
}

func (s *OperationServer) DismissOperations(ctx context.Context, req *pb.DismissOperationsRequest) (*pb.DismissOperationsResponse, error) {
	own, err := auth.TenantFromContext(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeUnauthenticated, err.Error()).WithCause(err)
	}
	var tenant uuid.UUID
	ids := make([]uuid.UUID, 0, len(req.GetNames()))
	for i, name := range req.GetNames() {
		named, id, err := operationID(name)
		if err != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
		}
		if named == uuid.Nil() {
			named = own
		}
		if i == 0 {
			tenant = named
		} else if named != tenant {
			return nil, connect.NewError(connect.CodePermissionDenied, errNamesSpanTenants.Error()).WithCause(errNamesSpanTenants)
		}
		ids = append(ids, id)
	}
	ctx, err = operationh.ActOnTenant(ctx, tenant)
	if err != nil {
		return nil, err
	}
	n, err := s.H.DismissOperations(ctx, ids)
	if err != nil {
		return nil, err
	}
	return &pb.DismissOperationsResponse{DismissedCount: safecast.Int32From64(n)}, nil
}

func (s *OperationServer) CancelOperation(ctx context.Context, req *pb.CancelOperationRequest) (*pb.Operation, error) {
	ctx, id, err := operationName(ctx, req.GetName())
	if err != nil {
		return nil, err
	}
	if err := s.H.CancelOperation(ctx, id); err != nil {
		return nil, err
	}
	op, err := s.H.GetOperation(ctx, id)
	if err != nil {
		return nil, err
	}
	out := operationToProto(op)
	nameForCaller(ctx, out, op)
	return out, nil
}

var _ paladinadminv1connect.PlatformOperationServiceHandler = (*OperationServer)(nil)

// operationID parses an operation's resource name, bare or qualified by
// tenant, into its tenant (uuid.Nil when bare) and id.
func operationID(name string) (uuid.UUID, uuid.UUID, error) {
	return apiutil.ParseOperationResource(name)
}

// operationName parses an operation's name and admits the request to the
// tenant it names (operationh.ActOnTenant).
func operationName(ctx context.Context, name string) (context.Context, uuid.UUID, error) {
	tenant, id, err := operationID(name)
	if err != nil {
		return ctx, uuid.Nil(), connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
	}
	ctx, err = operationh.ActOnTenant(ctx, tenant)
	return ctx, id, err
}

// nameForCaller names out, the projection of o, as the caller can read it
// back: qualified by tenant when o is not of the caller's own tenant, as a
// listing of another tenant's operations (tenant_id) returns them.
func nameForCaller(ctx context.Context, out *pb.Operation, o *operationh.Operation) {
	if out == nil {
		return
	}
	own := o.TenantID
	if p, err := auth.PrincipalFromContext(ctx); err == nil {
		own = p.TenantID
	}
	out.Name = apiutil.OperationName(own, o.TenantID, o.OperationID)
}

// errNamesSpanTenants refuses a dismissal whose names disagree on the tenant.
var errNamesSpanTenants = errors.New("operation names in one request must name the same tenant")

func operationToProto(o *operationh.Operation) *pb.Operation {
	if o == nil {
		return nil
	}
	out := &pb.Operation{
		Name:              fmt.Sprintf("operations/%s", o.OperationID),
		Type:              o.Type,
		Done:              o.State == operationh.StateSucceeded || o.State == operationh.StateFailed || o.State == operationh.StateCancelled,
		InitiatorTenantId: o.TenantID.String(),
		CreatedAt:         convx.TsProto(o.CreatedAt),
		UpdatedAt:         convx.TsProto(o.UpdatedAt),
		State:             convx.OperationState(o.State),
		InitiatorSubject:  o.InitiatorSubject,
		Target:            convx.OperationTarget(o.Type, o.Metadata),
		FailedCount:       o.FailedCount,
	}
	// The API's metadata is the operation's progress (AIP-151). The executor's
	// arguments stay internal: they are the worker's input, not a report.
	if o.DoneAt != nil {
		out.DoneAt = convx.TsProto(*o.DoneAt)
	}
	if o.DismissedAt != nil {
		out.DismissedAt = convx.TsProto(*o.DismissedAt)
	}
	if o.ExpireAt != nil {
		out.ExpireTime = convx.TsProto(*o.ExpireAt)
	}
	if md := convx.JSONToAny(o.Progress); md != nil {
		out.Metadata = md
	}
	switch o.State {
	case operationh.StateFailed, operationh.StateCancelled:
		out.Result = &pb.Operation_Error{
			Error: convx.OperationError(o.ErrorCode, o.ErrorMessage, o.Response,
				o.State == operationh.StateCancelled),
		}
	default:
		if resp := convx.JSONToAny(o.Response); resp != nil {
			out.Result = &pb.Operation_Response{Response: resp}
		}
	}
	return out
}
