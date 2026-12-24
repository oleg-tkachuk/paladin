package admin

import (
	"context"
	"fmt"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/connectshim/convx"
	"github.com/oleg-tkachuk/paladin/backend/internal/rpcerr"

	"connectrpc.com/connect/v2"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/eventsubh"
	pb "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/admin/v1"
	"github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/admin/v1/paladinadminv1connect"
)

type EventSubscriptionServer struct {
	paladinadminv1connect.UnimplementedEventSubscriptionServiceHandler
	H eventSubscriptionHandler
	// Tenants resolves the slug form of a subscription's resource name.
	// Subscriptions are RLS-isolated, so the handler needs the tenant's id
	// before it can read the row — see eventsubh.Handler.Get.
	Tenants TenantResolver
}

func NewEventSubscriptionServer(h *eventsubh.Handler, tenants TenantResolver) *EventSubscriptionServer {
	return &EventSubscriptionServer{H: h, Tenants: tenants}
}

// resolveSubscriptionName splits "tenants/{tenant_id_or_slug}/eventSubscriptions/{id}",
// resolving a slug to its id so the handler can scope the connection before
// reading.
func (s *EventSubscriptionServer) resolveSubscriptionName(ctx context.Context, name string) (uuid.UUID, uuid.UUID, error) {
	ref, subID, err := subscriptionFromName(name)
	if err != nil {
		return uuid.Nil(), uuid.Nil(), connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
	}
	id, err := uuid.Parse(subID)
	if err != nil {
		return uuid.Nil(), uuid.Nil(), connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
	}
	tenantID, err := resolveTenantRef(ctx, s.Tenants, ref)
	if err != nil {
		return uuid.Nil(), uuid.Nil(), err
	}
	return tenantID, id, nil
}

func (s *EventSubscriptionServer) CreateSubscription(ctx context.Context, req *pb.CreateSubscriptionRequest) (*pb.EventSubscription, error) {
	m := req
	tenantID, err := resolveTenantName(ctx, s.Tenants, m.GetParent())
	if err != nil {
		return nil, err
	}
	src := m.GetSubscription()
	kind, cfg := sinkToConfig(src.GetSink())
	out, err := s.H.Create(ctx, admindomain.EventSubscription{
		TenantID:   tenantID,
		CELFilter:  src.GetFilter(),
		SinkKind:   kind,
		SinkConfig: cfg,
		Disabled:   src.GetDisabled(),
	})
	if err != nil {
		return nil, err
	}
	return eventSubToProto(out), nil
}

func (s *EventSubscriptionServer) GetSubscription(ctx context.Context, req *pb.GetSubscriptionRequest) (*pb.EventSubscription, error) {
	tenantID, id, err := s.resolveSubscriptionName(ctx, req.GetName())
	if err != nil {
		return nil, err
	}
	out, err := s.H.Get(ctx, tenantID, id)
	if err != nil {
		return nil, err
	}
	return eventSubToProto(out), nil
}

// updateEventSubscriptionPaths are the EventSubscription fields
// UpdateSubscription applies.
var updateEventSubscriptionPaths = []string{
	admindomain.EventSubscriptionPathFilter,
	admindomain.EventSubscriptionPathSink,
	admindomain.EventSubscriptionPathDisabled,
}

func (s *EventSubscriptionServer) UpdateSubscription(ctx context.Context, req *pb.UpdateSubscriptionRequest) (*pb.EventSubscription, error) {
	m := req
	tenantID, id, err := s.resolveSubscriptionName(ctx, m.GetName())
	if err != nil {
		return nil, err
	}
	rv, err := convx.ParseRV(m.GetResourceVersion())
	if err != nil {
		return nil, rpcerr.New(connect.CodeInvalidArgument, fmt.Errorf("invalid resource_version: %w", err))
	}
	if err := convx.CheckMask(m.GetUpdateMask().GetPaths(), updateEventSubscriptionPaths); err != nil {
		return nil, err
	}
	src := m.GetSubscription()
	kind, cfg := sinkToConfig(src.GetSink())
	out, err := s.H.Update(ctx, tenantID, admindomain.EventSubscription{
		SubscriptionID: id,
		CELFilter:      src.GetFilter(),
		SinkKind:       kind,
		SinkConfig:     cfg,
		Disabled:       src.GetDisabled(),
	}, rv, m.GetUpdateMask().GetPaths())
	if err != nil {
		return nil, err
	}
	return eventSubToProto(out), nil
}

func (s *EventSubscriptionServer) DeleteSubscription(ctx context.Context, req *pb.DeleteSubscriptionRequest) (*pb.DeleteSubscriptionResponse, error) {
	tenantID, id, err := s.resolveSubscriptionName(ctx, req.GetName())
	if err != nil {
		return nil, err
	}
	rv, err := convx.ParseRV(req.GetResourceVersion())
	if err != nil {
		return nil, rpcerr.New(connect.CodeInvalidArgument, fmt.Errorf("invalid resource_version: %w", err))
	}
	if err := s.H.Delete(ctx, tenantID, id, rv); err != nil {
		return nil, err
	}
	return &pb.DeleteSubscriptionResponse{}, nil
}

func (s *EventSubscriptionServer) ListSubscriptions(ctx context.Context, req *pb.ListSubscriptionsRequest) (*pb.ListSubscriptionsResponse, error) {
	m := req
	args := admindomain.ListEventSubscriptionsArgs{PageSize: m.GetPage().GetPageSize()}
	// An unresolvable parent is an error, never an unscoped listing.
	if m.GetParent() != "" {
		id, err := resolveTenantName(ctx, s.Tenants, m.GetParent())
		if err != nil {
			return nil, err
		}
		args.TenantID = id
	}
	if tok := m.GetPage().GetPageToken(); tok != "" {
		id, err := uuid.Parse(tok)
		if err != nil {
			return nil, rpcerr.New(connect.CodeInvalidArgument, fmt.Errorf("invalid page_token: %w", err))
		}
		args.AfterID = id
	}
	list, next, err := s.H.List(ctx, args)
	if err != nil {
		return nil, err
	}
	out := &pb.ListSubscriptionsResponse{Page: convx.PageResponseProto(next)}
	for i := range list {
		out.Subscriptions = append(out.Subscriptions, eventSubToProto(&list[i]))
	}
	return out, nil
}

func (s *EventSubscriptionServer) TestSubscription(ctx context.Context, req *pb.TestSubscriptionRequest) (*pb.TestSubscriptionResponse, error) {
	tenantID, id, err := s.resolveSubscriptionName(ctx, req.GetName())
	if err != nil {
		return nil, err
	}
	if err := s.H.TestSubscription(ctx, tenantID, id); err != nil {
		return nil, err
	}
	return &pb.TestSubscriptionResponse{Delivered: true}, nil
}

func (s *EventSubscriptionServer) RedriveFailedDeliveries(ctx context.Context, req *pb.RedriveFailedDeliveriesRequest) (*pb.RedriveFailedDeliveriesResponse, error) {
	tenantID, id, err := s.resolveSubscriptionName(ctx, req.GetName())
	if err != nil {
		return nil, err
	}
	n, err := s.H.RedriveFailedDeliveries(ctx, tenantID, id)
	if err != nil {
		return nil, err
	}
	return &pb.RedriveFailedDeliveriesResponse{Requeued: n}, nil
}

var _ paladinadminv1connect.EventSubscriptionServiceHandler = (*EventSubscriptionServer)(nil)
