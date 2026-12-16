package admin

import (
	"context"
	"fmt"
	"strings"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/connectshim/convx"
	"github.com/oleg-tkachuk/paladin/backend/internal/rpcerr"

	"connectrpc.com/connect/v2"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/quotah"
	pb "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/admin/v1"
	"github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/admin/v1/paladinadminv1connect"
)

type QuotaServer struct {
	paladinadminv1connect.UnimplementedQuotaServiceHandler
	H quotaHandler
}

func NewQuotaServer(h *quotah.Handler) *QuotaServer { return &QuotaServer{H: h} }

func (s *QuotaServer) GetQuota(ctx context.Context, req *pb.GetQuotaRequest) (*pb.Quota, error) {
	scope, err := parseQuotaName(req.GetName())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
	}
	var q *admindomain.Quota
	if scope.tenantID != uuid.Nil() {
		q, err = s.H.GetTenantQuota(ctx, scope.tenantID)
	} else {
		q, err = s.H.GetBucketQuota(ctx, scope.backendID, scope.bucketName)
	}
	if err != nil {
		return nil, err
	}
	return quotaToProto(q), nil
}

func (s *QuotaServer) SetQuota(ctx context.Context, req *pb.SetQuotaRequest) (*pb.Quota, error) {
	m := req
	scope, err := parseQuotaName(m.GetName())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
	}
	rv, err := convx.ParseRV(m.GetResourceVersion())
	if err != nil {
		return nil, rpcerr.New(connect.CodeInvalidArgument, fmt.Errorf("invalid resource_version: %w", err))
	}
	src := m.GetQuota()
	q := admindomain.Quota{
		ResourceVersion: rv,
		TenantID:        scope.tenantID,
		BackendID:       scope.backendID,
		BucketName:      scope.bucketName,
		// Presence carries the meaning: an absent cap is none.
		MaxTotalBytes:       src.MaxTotalBytes,
		MaxObjectCount:      src.MaxObjectCount,
		MaxBytesPerDay:      src.MaxBytesPerDay,
		MaxObjectsPerDay:    src.MaxObjectsPerDay,
		MaxShareLinksActive: src.MaxShareLinksActive,
	}
	out, err := s.H.SetQuota(ctx, q, m.GetUpdateMask().GetPaths())
	if err != nil {
		return nil, err
	}
	return quotaToProto(out), nil
}

func (s *QuotaServer) ResetUsage(ctx context.Context, req *pb.ResetUsageRequest) (*pb.Quota, error) {
	scope, err := parseQuotaName(req.GetName())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
	}
	// Need quota_id to reset; load first, then read again so the response
	// carries the cleared counters rather than the ones just reset.
	load := func() (*admindomain.Quota, error) {
		if scope.tenantID != uuid.Nil() {
			return s.H.GetTenantQuota(ctx, scope.tenantID)
		}
		return s.H.GetBucketQuota(ctx, scope.backendID, scope.bucketName)
	}
	q, err := load()
	if err != nil {
		return nil, err
	}
	if err := s.H.ResetUsage(ctx, q.QuotaID); err != nil {
		return nil, err
	}
	after, err := load()
	if err != nil {
		return nil, err
	}
	return quotaToProto(after), nil
}

var _ paladinadminv1connect.QuotaServiceHandler = (*QuotaServer)(nil)

// quotaScope decodes either form of Quota.name.
type quotaScope struct {
	tenantID   uuid.UUID
	backendID  string
	bucketName string
}

func parseQuotaName(name string) (quotaScope, error) {
	parts := strings.Split(name, "/")
	switch {
	case len(parts) == 3 && parts[0] == "tenants" && parts[2] == "quota":
		id, err := uuid.Parse(parts[1])
		if err != nil {
			return quotaScope{}, fmt.Errorf("invalid tenant id in %q: %w", name, err)
		}
		return quotaScope{tenantID: id}, nil
	case len(parts) == 5 && parts[0] == "storageBackends" && parts[2] == "buckets" && parts[4] == "quota":
		return quotaScope{backendID: parts[1], bucketName: parts[3]}, nil
	}
	return quotaScope{}, fmt.Errorf("invalid quota name %q", name)
}
