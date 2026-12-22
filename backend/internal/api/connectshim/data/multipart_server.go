package data

import (
	"context"
	"fmt"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/connectshim/convx"
	"github.com/oleg-tkachuk/paladin/backend/internal/rpcerr"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/multiparth"
	commonpb "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/common/v1"
	pb "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/data/v1"
	"github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/data/v1/paladindatav1connect"
)

type MultipartServer struct {
	paladindatav1connect.UnimplementedMultipartUploadServiceHandler
	H multipartHandler
}

func NewMultipartServer(h *multiparth.Handler) *MultipartServer { return &MultipartServer{H: h} }

func (s *MultipartServer) InitiateMultipartUpload(ctx context.Context, req *pb.InitiateMultipartUploadRequest) (*pb.InitiateMultipartUploadResponse, error) {
	m := req
	ctx, collection, err := collectionNameParts(ctx, m.GetParent())
	if err != nil {
		return nil, badName(err)
	}
	sess, err := s.H.InitiateMultipartUpload(ctx, multiparth.InitiateArgs{
		Collection:      collection,
		Key:             m.GetKey(),
		ContentType:     m.GetContentType(),
		SizeHint:        m.GetSizeBytes(),
		ChecksumAlgo:    checksumAlgoStr(m.GetChecksumAlgorithm()),
		Metadata:        m.GetMetadata(),
		Tags:            m.GetTags(),
		ExternalRef:     m.GetExternalRef(),
		ReplaceExisting: m.GetReplaceExisting(),
	})
	if err != nil {
		return nil, err
	}
	return &pb.InitiateMultipartUploadResponse{
		// Object's full state is fetched lazily via GetObject; we surface the
		// minimal envelope here — plus `name`, without which the caller
		// cannot continue: PresignPart and Complete both address the upload
		// by object_name, and there is nowhere else to get it.
		Object: &pb.Object{
			Name: fmt.Sprintf("tenants/%s/collections/%s/objects/%s",
				sess.TenantID, sess.Collection, sess.ObjectID),
			ObjectId:   sess.ObjectID.String(),
			TenantId:   sess.TenantID.String(),
			Collection: sess.Collection,
			Key:        sess.Key,
		},
		UploadId:            sess.UploadID,
		RecommendedPartSize: sess.PartSizeBytes,
		TotalParts:          sess.TotalParts,
	}, nil
}

func (s *MultipartServer) PresignPart(ctx context.Context, req *pb.PresignPartRequest) (*pb.PresignPartResponse, error) {
	m := req
	ctx, want, err := sessionRef(ctx, m.GetObjectName())
	if err != nil {
		return nil, err
	}
	url, headers, expires, err := s.H.PresignPart(ctx, m.GetUploadId(), m.GetPartNumber(), m.GetTtl().AsDuration(), m.GetChecksumValue(), want)
	if err != nil {
		return nil, err
	}
	return &pb.PresignPartResponse{
		UploadUrl: presignedUrlProto(url, "PUT", headers, expires, "", nil),
	}, nil
}

func (s *MultipartServer) CompleteMultipartUpload(ctx context.Context, req *pb.CompleteMultipartUploadRequest) (*pb.Object, error) {
	m := req
	parts := make([]multiparth.PartETag, 0, len(m.GetParts()))
	for _, p := range m.GetParts() {
		parts = append(parts, multiparth.PartETag{
			PartNumber:    p.GetPartNumber(),
			ETag:          p.GetEtag(),
			ChecksumValue: p.GetChecksumValue(),
		})
	}
	// The session row names the object; the name is checked so that its
	// tenant scopes the request like every other name.
	ctx, _, _, err := objectNameParts(ctx, m.GetObjectName())
	if err != nil {
		return nil, badName(err)
	}
	obj, err := s.H.CompleteMultipartUpload(ctx, multiparth.CompleteArgs{
		UploadID: m.GetUploadId(),
		Parts:    parts,
	})
	if err != nil {
		return nil, err
	}
	// The object as stored, as CompleteObject answers. It used to be the name
	// alone, so every client read it back with GetObject. A read that failed
	// after the completion leaves only the name, which is all that is sure.
	if obj.Collection == "" {
		return &pb.Object{Name: m.GetObjectName()}, nil
	}
	return objectToProto(&obj), nil
}

func (s *MultipartServer) AbortMultipartUpload(ctx context.Context, req *pb.AbortMultipartUploadRequest) (*pb.AbortMultipartUploadResponse, error) {
	ctx, want, err := sessionRef(ctx, req.GetObjectName())
	if err != nil {
		return nil, err
	}
	if err := s.H.AbortMultipartUpload(ctx, req.GetUploadId(), want); err != nil {
		return nil, err
	}
	return &pb.AbortMultipartUploadResponse{}, nil
}

func (s *MultipartServer) ListParts(ctx context.Context, req *pb.ListPartsRequest) (*pb.ListPartsResponse, error) {
	m := req
	ctx, want, err := sessionRef(ctx, m.GetObjectName())
	if err != nil {
		return nil, err
	}
	parts, next, err := s.H.ListParts(ctx, m.GetUploadId(), m.GetPage().GetPageSize(), m.GetPage().GetPageToken(), want)
	if err != nil {
		return nil, err
	}
	out := &pb.ListPartsResponse{Page: convx.PageResponseProto(next)}
	for i := range parts {
		out.Parts = append(out.Parts, &pb.PartInfo{
			PartNumber: parts[i].PartNumber,
			SizeBytes:  parts[i].SizeBytes,
			Etag:       parts[i].ETag,
			UploadedAt: convx.TsProto(parts[i].UploadedAt),
		})
	}
	return out, nil
}

var _ paladindatav1connect.MultipartUploadServiceHandler = (*MultipartServer)(nil)

// silence unused
var _ = durationpb.New
var _ = commonpb.PageResponse{}

// sessionRef parses the object_name every per-session multipart RPC carries.
// The name is the caller's statement of which object the upload belongs to;
// the handler checks it against the session. An unparseable name is rejected
// here rather than silently treated as "no claim".
// The returned ctx is scoped to the name's tenant (scopeToTenant); the
// handler must be called with it.
func sessionRef(ctx context.Context, objectName string) (context.Context, multiparth.SessionRef, error) {
	ctx, collection, objectID, err := objectNameParts(ctx, objectName)
	if err != nil {
		return ctx, multiparth.SessionRef{}, badName(err)
	}
	id, err := uuid.Parse(objectID)
	if err != nil {
		return ctx, multiparth.SessionRef{}, rpcerr.New(connect.CodeInvalidArgument, fmt.Errorf("invalid object_id in object_name: %w", err))
	}
	return ctx, multiparth.SessionRef{Collection: collection, ObjectID: id}, nil
}
