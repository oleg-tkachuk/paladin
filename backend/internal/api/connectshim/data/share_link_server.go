package data

import (
	"connectrpc.com/connect/v2"

	"context"
	"slices"
	"time"
	"uuid"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/sharelinkh"
	"github.com/oleg-tkachuk/paladin/backend/internal/sharelink"
	commonpb "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/common/v1"
	pb "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/data/v1"
	"github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/data/v1/paladindatav1connect"
	"github.com/oleg-tkachuk/paladin/sdk/go/paladin"
)

// ShareLinkServer is ShareLinkService over sharelinkh.Handler.
type ShareLinkServer struct {
	paladindatav1connect.UnimplementedShareLinkServiceHandler
	H *sharelinkh.Handler
}

func NewShareLinkServer(h *sharelinkh.Handler) *ShareLinkServer { return &ShareLinkServer{H: h} }

var _ paladindatav1connect.ShareLinkServiceHandler = (*ShareLinkServer)(nil)

func (s *ShareLinkServer) CreateShareLink(ctx context.Context, req *pb.CreateShareLinkRequest) (*pb.CreateShareLinkResponse, error) {
	ctx, collection, objectID, err := objectNameParts(ctx, req.GetObject())
	if err != nil {
		return nil, badName(err)
	}
	// 0 is unlimited to the service; a ceiling is at least 1.
	var maxDownloads int64
	switch {
	case req.GetUnlimitedDownloads():
	case req.GetMaxDownloads() >= 1:
		maxDownloads = req.GetMaxDownloads()
	default:
		return nil, connect.NewError(connect.CodeInvalidArgument, "give max_downloads of at least 1, or unlimited_downloads")
	}
	v, url, err := s.H.Create(ctx, sharelinkh.CreateArgs{
		Collection: collection,
		ObjectID:   objectID,
		Request: sharelink.Request{
			TTL:          req.GetTtl().AsDuration(),
			MaxDownloads: maxDownloads,
			SourceIPCIDR: req.GetSourceIpCidr(),
			Disposition:  dispositionFromProto(req.GetContentDisposition()),
			Note:         req.GetNote(),
		},
	})
	if err != nil {
		return nil, err
	}
	return &pb.CreateShareLinkResponse{ShareLink: shareLinkToProto(v), Url: url}, nil
}

func (s *ShareLinkServer) GetShareLink(ctx context.Context, req *pb.GetShareLinkRequest) (*pb.ShareLink, error) {
	ctx, id, err := shareLinkNameParts(ctx, req.GetName())
	if err != nil {
		return nil, badName(err)
	}
	v, err := s.H.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	return shareLinkToProto(v), nil
}

func (s *ShareLinkServer) ListShareLinks(ctx context.Context, req *pb.ListShareLinksRequest) (*pb.ListShareLinksResponse, error) {
	parent, err := paladin.ParseTenantName(req.GetParent())
	if err != nil {
		return nil, badName(err)
	}
	ctx, err = scopeToTenant(ctx, parent.Tenant)
	if err != nil {
		return nil, err
	}
	args := sharelinkh.ListArgs{
		PageSize:  int(req.GetPage().GetPageSize()),
		PageToken: req.GetPage().GetPageToken(),
	}
	if c := req.GetCollection(); c != "" {
		n, err := paladin.ParseCollectionName(c)
		if err != nil {
			return nil, badName(err)
		}
		if ctx, err = scopeToTenant(ctx, n.Tenant); err != nil {
			return nil, err
		}
		args.Collection = n.Collection
	}
	if o := req.GetObject(); o != "" {
		var n paladin.ObjectName
		ctx, n, err = parseObjectName(ctx, o)
		if err != nil {
			return nil, badName(err)
		}
		if args.Collection != "" && args.Collection != n.Collection {
			return nil, badName(errObjectOutsideCollection)
		}
		args.Collection, args.ObjectID = n.Collection, n.Object
	}
	for _, st := range req.GetStates() {
		if v, ok := stateFromProto(st); ok && !slices.Contains(args.States, v) {
			args.States = append(args.States, v)
		}
	}
	views, next, err := s.H.List(ctx, args)
	if err != nil {
		return nil, err
	}
	out := &pb.ListShareLinksResponse{Page: &commonpb.PageResponse{NextPageToken: next}}
	for _, v := range views {
		out.ShareLinks = append(out.ShareLinks, shareLinkToProto(v))
	}
	return out, nil
}

func (s *ShareLinkServer) RevokeShareLink(ctx context.Context, req *pb.RevokeShareLinkRequest) (*pb.ShareLink, error) {
	ctx, id, err := shareLinkNameParts(ctx, req.GetName())
	if err != nil {
		return nil, badName(err)
	}
	v, err := s.H.Revoke(ctx, id)
	if err != nil {
		return nil, err
	}
	return shareLinkToProto(v), nil
}

type nameError string

func (e nameError) Error() string { return string(e) }

const errObjectOutsideCollection = nameError("object is not in the collection named")

// shareLinkNameParts decodes "tenants/{tenant}/shareLinks/{id}" and scopes ctx
// as parseObjectName does.
func shareLinkNameParts(ctx context.Context, name string) (context.Context, string, error) {
	tenant, id, err := sharelinkh.ParseName(name)
	if err != nil {
		return ctx, "", err
	}
	ctx, err = scopeToTenant(ctx, tenant)
	if err != nil {
		return ctx, "", err
	}
	nameForAudit(ctx, name)
	return ctx, id, nil
}

func dispositionFromProto(d pb.ShareLinkContentDisposition) string {
	if d == pb.ShareLinkContentDisposition_SHARE_LINK_CONTENT_DISPOSITION_INLINE {
		return sharelink.DispositionInline
	}
	return sharelink.DispositionAttachment
}

func dispositionToProto(d string) pb.ShareLinkContentDisposition {
	if d == sharelink.DispositionInline {
		return pb.ShareLinkContentDisposition_SHARE_LINK_CONTENT_DISPOSITION_INLINE
	}
	return pb.ShareLinkContentDisposition_SHARE_LINK_CONTENT_DISPOSITION_ATTACHMENT
}

var shareLinkStates = map[sharelink.State]pb.ShareLinkState{
	sharelink.StateActive:    pb.ShareLinkState_SHARE_LINK_STATE_ACTIVE,
	sharelink.StateExpired:   pb.ShareLinkState_SHARE_LINK_STATE_EXPIRED,
	sharelink.StateExhausted: pb.ShareLinkState_SHARE_LINK_STATE_EXHAUSTED,
	sharelink.StateRevoked:   pb.ShareLinkState_SHARE_LINK_STATE_REVOKED,
	sharelink.StateOrphaned:  pb.ShareLinkState_SHARE_LINK_STATE_ORPHANED,
}

func stateFromProto(s pb.ShareLinkState) (sharelink.State, bool) {
	for k, v := range shareLinkStates {
		if v == s {
			return k, true
		}
	}
	return 0, false
}

func tsOrNil(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t)
}

func shareLinkToProto(v sharelink.View) *pb.ShareLink {
	l := v.Link
	out := &pb.ShareLink{
		Name:               sharelinkh.Name(l.TenantID, l.ID),
		Object:             paladin.ObjectName{CollectionName: paladin.CollectionName{Tenant: l.TenantID.String(), Collection: l.Collection}, Object: l.ObjectID.String()}.String(),
		CreatedBy:          l.CreatedBy,
		CreateTime:         tsOrNil(l.CreatedAt),
		ExpireTime:         tsOrNil(l.ExpiresAt),
		Downloads:          v.Downloads,
		State:              shareLinkStates[v.State],
		RevokeTime:         tsOrNil(l.RevokedAt),
		RevokeReason:       l.RevokeReason,
		Note:               l.Note,
		ContentDisposition: dispositionToProto(l.Disposition),
		SourceIpCidr:       slices.Clone(l.SourceIPCIDR),
		VersionCurrent:     l.VersionCurrent,
	}
	if l.VersionID != uuid.Nil() {
		out.VersionId = l.VersionID.String()
	}
	if l.Limited() {
		n := l.MaxDownloads
		out.MaxDownloads = &n
	}
	return out
}
