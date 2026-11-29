package admin

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"uuid"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/connectshim/convx"
	"github.com/oleg-tkachuk/paladin/backend/internal/rpcerr"
	pb "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/admin/v1"
)

// ListFailedReplicas returns one page of the bucket's failed replicas
// (ADR-0050).
func (s *BucketServer) ListFailedReplicas(ctx context.Context, req *pb.ListFailedReplicasRequest) (*pb.ListFailedReplicasResponse, error) {
	backend, name, err := bucketNameParts(req.GetName())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
	}
	args := admindomain.ListFailedReplicasArgs{BackendID: backend, BucketName: name, PageSize: req.GetPage().GetPageSize()}
	if t := req.GetTenantId(); t != "" {
		id, err := uuid.Parse(t)
		if err != nil {
			return nil, rpcerr.New(connect.CodeInvalidArgument, fmt.Errorf("tenant_id must be a tenant UUID: %w", err))
		}
		args.TenantID = &id
	}
	if tok := req.GetPage().GetPageToken(); tok != "" {
		after, err := decodeReplicaCursor(tok)
		if err != nil {
			return nil, rpcerr.New(connect.CodeInvalidArgument, err)
		}
		args.After = &after
	}
	page, next, err := s.H.ListFailedReplicas(ctx, args, req.GetFilter())
	if err != nil {
		return nil, err
	}
	out := &pb.ListFailedReplicasResponse{
		Replicas: make([]*pb.FailedReplica, 0, len(page)),
		Page:     convx.PageResponseProto(""),
	}
	if next != nil {
		out.Page = convx.PageResponseProto(encodeReplicaCursor(*next))
	}
	for _, r := range page {
		out.Replicas = append(out.Replicas, &pb.FailedReplica{
			Location:      replicaLocationToProto(r.ReplicaLocation),
			Attempts:      r.Attempts,
			LastError:     r.LastError,
			NextAttemptAt: timestamppb.New(r.NextAttemptAt),
			UpdatedAt:     timestamppb.New(r.UpdatedAt),
			InFlight:      r.InFlight,
		})
	}
	return out, nil
}

// RedriveReplicas makes one failed replica, or every failed replica of the
// bucket, due now.
func (s *BucketServer) RedriveReplicas(ctx context.Context, req *pb.RedriveReplicasRequest) (*pb.RedriveReplicasResponse, error) {
	backend, name, err := bucketNameParts(req.GetName())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
	}
	var n int64
	switch {
	case req.GetReplica() != nil:
		loc, err := replicaLocationFromProto(req.GetReplica())
		if err != nil {
			return nil, err
		}
		if n, err = s.H.RedriveReplica(ctx, backend, name, loc); err != nil {
			return nil, err
		}
	case req.GetAllFailed():
		if n, err = s.H.RedriveFailedReplicas(ctx, backend, name); err != nil {
			return nil, err
		}
	default:
		return nil, connect.NewError(connect.CodeInvalidArgument, "name a replica, or set all_failed")
	}
	return &pb.RedriveReplicasResponse{Redriven: n}, nil
}

func replicaLocationToProto(l admindomain.ReplicaLocation) *pb.ReplicaLocation {
	return &pb.ReplicaLocation{TenantId: l.TenantID.String(), Collection: l.Collection, Key: l.Key}
}

func replicaLocationFromProto(l *pb.ReplicaLocation) (admindomain.ReplicaLocation, error) {
	id, err := uuid.Parse(l.GetTenantId())
	if err != nil {
		return admindomain.ReplicaLocation{}, rpcerr.New(connect.CodeInvalidArgument,
			fmt.Errorf("replica.tenant_id must be a tenant UUID: %w", err))
	}
	return admindomain.ReplicaLocation{TenantID: id, Collection: l.GetCollection(), Key: l.GetKey()}, nil
}

// replicaCursor is a failed-replica page token: the location the previous
// page ended at. A key may hold any character, "/" included, so the token is
// the location encoded whole rather than its parts joined.
type replicaCursor struct {
	TenantID   uuid.UUID `json:"t"`
	Collection string    `json:"c"`
	Key        string    `json:"k"`
}

// errReplicaCursor refuses a page token this list did not mint.
var errReplicaCursor = errors.New("malformed page token")

func encodeReplicaCursor(l admindomain.ReplicaLocation) string {
	b, _ := json.Marshal(replicaCursor{TenantID: l.TenantID, Collection: l.Collection, Key: l.Key})
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeReplicaCursor(tok string) (admindomain.ReplicaLocation, error) {
	raw, err := base64.RawURLEncoding.DecodeString(tok)
	if err != nil {
		return admindomain.ReplicaLocation{}, errReplicaCursor
	}
	var c replicaCursor
	if err := json.Unmarshal(raw, &c); err != nil || c.TenantID == uuid.Nil() || c.Collection == "" || c.Key == "" {
		return admindomain.ReplicaLocation{}, errReplicaCursor
	}
	return admindomain.ReplicaLocation{TenantID: c.TenantID, Collection: c.Collection, Key: c.Key}, nil
}
