package data

import (
	"context"
	"fmt"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/apiutil"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/connectshim/convx"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/safecast"
	commonpb "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/common/v1"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/operationh"
	pb "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/data/v1"
	"github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/data/v1/paladindatav1connect"
)

// OperationServer is the data-plane mirror — caller sees only operations
// they initiated (filtering is enforced inside the v1 operation.Handler via
// JWT tenant context).
type OperationServer struct {
	paladindatav1connect.UnimplementedOperationServiceHandler
	H operationHandler
}

func NewOperationServer(h *operationh.Handler) *OperationServer { return &OperationServer{H: h} }

func (s *OperationServer) GetOperation(ctx context.Context, req *pb.GetOperationRequest) (*pb.Operation, error) {
	ctx, id, err := dataOperationName(ctx, req.GetName())
	if err != nil {
		return nil, badName(err)
	}
	op, err := s.H.GetOperation(ctx, id)
	if err != nil {
		return nil, err
	}
	out := dataOperationToProto(op)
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
	}
	list, next, err := s.H.ListOperations(ctx, in)
	if err != nil {
		return nil, err
	}
	out := &pb.ListOperationsResponse{Page: convx.PageResponseProto(next)}
	for i := range list {
		op := dataOperationToProto(&list[i])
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
	ids := make([]uuid.UUID, 0, len(req.GetNames()))
	for _, name := range req.GetNames() {
		var id uuid.UUID
		var err error
		ctx, id, err = dataOperationName(ctx, name)
		if err != nil {
			return nil, badName(err)
		}
		ids = append(ids, id)
	}
	n, err := s.H.DismissOperations(ctx, ids)
	if err != nil {
		return nil, err
	}
	return &pb.DismissOperationsResponse{DismissedCount: safecast.Int32From64(n)}, nil
}

func (s *OperationServer) CancelOperation(ctx context.Context, req *pb.CancelOperationRequest) (*pb.Operation, error) {
	ctx, id, err := dataOperationName(ctx, req.GetName())
	if err != nil {
		return nil, badName(err)
	}
	if err := s.H.CancelOperation(ctx, id); err != nil {
		return nil, err
	}
	op, err := s.H.GetOperation(ctx, id)
	if err != nil {
		return nil, err
	}
	out := dataOperationToProto(op)
	nameForCaller(ctx, out, op)
	return out, nil
}

var _ paladindatav1connect.OperationServiceHandler = (*OperationServer)(nil)

// dataOperationID parses an operation's resource name, bare or qualified by
// tenant, into its tenant (uuid.Nil when bare) and id.
func dataOperationID(name string) (uuid.UUID, uuid.UUID, error) {
	return apiutil.ParseOperationResource(name)
}

// dataOperationName parses an operation's name and admits the request to the
// tenant it names, as every other tenant-qualified name is (scopeToTenant):
// the caller's own tenant, or another for a platform admin, the request then
// acting on that tenant.
func dataOperationName(ctx context.Context, name string) (context.Context, uuid.UUID, error) {
	tenant, id, err := dataOperationID(name)
	if err != nil {
		return ctx, uuid.Nil(), err
	}
	if tenant == uuid.Nil() {
		// The bare form names the caller's own tenant. Scoped as that, so a
		// DismissOperations that mixes it with another tenant's name is
		// refused as spanning tenants rather than read in either one.
		p, perr := auth.PrincipalFromContext(ctx)
		if perr != nil || p.TenantID == uuid.Nil() {
			return ctx, id, nil
		}
		tenant = p.TenantID
	}
	ctx, err = scopeToTenant(ctx, tenant.String())
	return ctx, id, err
}

// nameForCaller names out, the projection of o, as the caller can read it
// back: qualified by tenant when o is not of the caller's own tenant.
func nameForCaller(ctx context.Context, out *pb.Operation, o *operationh.Operation) {
	if out != nil {
		out.Name = operationNameFor(ctx, o.TenantID, o.OperationID)
	}
}

// operationNameFor is the name of operation id of tenant as the caller of ctx
// is given it (apiutil.OperationName). A context with no principal never
// reaches a handler; the bare name is what it would have had.
func operationNameFor(ctx context.Context, tenant, id uuid.UUID) string {
	var own uuid.UUID
	if p, err := auth.PrincipalFromContext(ctx); err == nil {
		own = p.TenantID
	} else {
		own = tenant
	}
	return apiutil.OperationName(own, tenant, id)
}

func dataOperationToProto(o *operationh.Operation) *pb.Operation {
	if o == nil {
		return nil
	}
	out := &pb.Operation{
		Name:             fmt.Sprintf("operations/%s", o.OperationID),
		Type:             o.Type,
		Done:             o.State == operationh.StateSucceeded || o.State == operationh.StateFailed || o.State == operationh.StateCancelled,
		CreatedAt:        convx.TsProto(o.CreatedAt),
		UpdatedAt:        convx.TsProto(o.UpdatedAt),
		State:            convx.OperationState(o.State),
		InitiatorSubject: o.InitiatorSubject,
		Target:           convx.OperationTarget(o.Type, o.Metadata),
		FailedCount:      o.FailedCount,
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
