package data

import (
	"context"
	"slices"
	"testing"
	"time"
	"uuid"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/sharelinkh"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
	"github.com/oleg-tkachuk/paladin/backend/internal/sharelink"
	"github.com/oleg-tkachuk/paladin/backend/internal/sharelink/sharelinktest"
	pb "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/data/v1"
)

type allowAll struct{}

func (allowAll) IsAuthorized(context.Context, *cedar.Principal, cedar.Action, *cedar.Resource, cedar.RequestContext) (cedar.Decision, error) {
	return cedar.DecisionAllow, nil
}

func TestShareLinkToProtoCarriesWhetherItsVersionIsCurrent(t *testing.T) {
	for _, current := range []bool{true, false} {
		v := sharelink.View{Link: sharelink.Link{
			ID: uuid.NewV7(), TenantID: uuid.NewV7(), ObjectID: uuid.NewV7(), Collection: "docs",
			VersionID: uuid.NewV7(), VersionCurrent: current,
		}}
		if got := shareLinkToProto(v).GetVersionCurrent(); got != current {
			t.Errorf("version_current = %v, want %v", got, current)
		}
	}
}

func shareLinkServer(t *testing.T) (*ShareLinkServer, *sharelinktest.Backend) {
	t.Helper()
	backend, svc := sharelinktest.New(t)
	backend.Objects[objUUID] = sharelink.PinnedObject{Available: true, Collection: "c1", Key: "k", ContentType: "application/pdf"}
	return NewShareLinkServer(sharelinkh.NewHandler(svc, backend, allowAll{})), backend
}

const shareCollection = "/collections/c1"

func shareObject() string {
	return "tenants/" + tenantA.String() + shareCollection + "/objects/" + objUUID.String()
}

func TestCreateShareLinkForwardsWhatTheCallerAsked(t *testing.T) {
	s, backend := shareLinkServer(t)
	resp, err := s.CreateShareLink(ctxTenant(tenantA), &pb.CreateShareLinkRequest{
		Object: shareObject(), Ttl: durationpb.New(time.Hour), DownloadCeiling: &pb.CreateShareLinkRequest_MaxDownloads{MaxDownloads: 3},
		SourceIpCidr: []string{"10.0.0.0/8"}, Note: "q1",
		ContentDisposition: pb.ShareLinkContentDisposition_SHARE_LINK_CONTENT_DISPOSITION_INLINE,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(backend.Links) != 1 {
		t.Fatalf("%d links on record, want 1", len(backend.Links))
	}
	for _, l := range backend.Links {
		if l.MaxDownloads != 3 || l.Note != "q1" || l.Disposition != sharelink.DispositionInline || !slices.Equal(l.SourceIPCIDR, []string{"10.0.0.0/8"}) {
			t.Errorf("link on record = %+v", l)
		}
	}
	link := resp.GetShareLink()
	if link.GetObject() != shareObject() || link.GetMaxDownloads() != 3 || link.GetContentDisposition() != pb.ShareLinkContentDisposition_SHARE_LINK_CONTENT_DISPOSITION_INLINE || link.GetCreateTime() == nil || link.GetRevokeTime() != nil {
		t.Errorf("answered %v", link)
	}
}

// A link with no download limit has to be asked for: a limit left out is
// refused, not read as none.
func TestCreateShareLinkNeedsADownloadLimitOrUnlimited(t *testing.T) {
	s, backend := shareLinkServer(t)
	req := &pb.CreateShareLinkRequest{Object: shareObject(), Ttl: durationpb.New(time.Hour)}
	if _, err := s.CreateShareLink(ctxTenant(tenantA), req); connect.CodeOf(err) != connect.CodeInvalidArgument || len(backend.Links) != 0 {
		t.Errorf("no limit given: %v, %d links; want InvalidArgument and none", err, len(backend.Links))
	}
	req.DownloadCeiling = &pb.CreateShareLinkRequest_UnlimitedDownloads{UnlimitedDownloads: true}
	resp, err := s.CreateShareLink(ctxTenant(tenantA), req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.GetShareLink().MaxDownloads != nil {
		t.Errorf("max_downloads = %d on an unlimited link", resp.GetShareLink().GetMaxDownloads())
	}
}

func TestListShareLinksFiltersByState(t *testing.T) {
	s, backend := shareLinkServer(t)
	states := map[pb.ShareLinkState]sharelink.Marks{
		pb.ShareLinkState_SHARE_LINK_STATE_ACTIVE:    {ExpiresAt: time.Now().Add(time.Hour)},
		pb.ShareLinkState_SHARE_LINK_STATE_EXPIRED:   {ExpiresAt: time.Now().Add(-time.Hour)},
		pb.ShareLinkState_SHARE_LINK_STATE_REVOKED:   {RevokedAt: time.Now()},
		pb.ShareLinkState_SHARE_LINK_STATE_ORPHANED:  {OrphanedAt: time.Now()},
		pb.ShareLinkState_SHARE_LINK_STATE_EXHAUSTED: {ExhaustedAt: time.Now()},
	}
	for _, marks := range states {
		id := uuid.New()
		backend.Links[id] = sharelink.Link{ID: id, TenantID: tenantA, Collection: "c1", ObjectID: objUUID, Marks: marks}
	}
	for state := range states {
		resp, err := s.ListShareLinks(ctxTenant(tenantA), &pb.ListShareLinksRequest{
			Parent: "tenants/" + tenantA.String(), States: []pb.ShareLinkState{state, state},
		})
		if err != nil {
			t.Fatal(err)
		}
		if links := resp.GetShareLinks(); len(links) != 1 || links[0].GetState() != state {
			t.Errorf("filter %v answered %v", state, links)
		}
	}
}

func TestListShareLinksRefusesAnObjectOutsideTheCollection(t *testing.T) {
	s, _ := shareLinkServer(t)
	_, err := s.ListShareLinks(ctxTenant(tenantA), &pb.ListShareLinksRequest{
		Parent: "tenants/" + tenantA.String(), Collection: "tenants/" + tenantA.String() + "/collections/other", Object: shareObject(),
	})
	if connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("error %v, want InvalidArgument", err)
	}
}

func TestShareLinksOfAnotherTenantAreRefused(t *testing.T) {
	s, backend := shareLinkServer(t)
	id := uuid.New()
	backend.Links[id] = sharelink.Link{ID: id, TenantID: tenantA, Collection: "c1", ObjectID: objUUID}
	link := sharelinkh.Name(tenantA, id)
	ctx := ctxTenant(uuid.New())
	for name, call := range map[string]func() error{
		"Create": func() error {
			_, err := s.CreateShareLink(ctx, &pb.CreateShareLinkRequest{Object: shareObject(), Ttl: durationpb.New(time.Hour), DownloadCeiling: &pb.CreateShareLinkRequest_MaxDownloads{MaxDownloads: 1}})
			return err
		},
		"Get": func() error { _, err := s.GetShareLink(ctx, &pb.GetShareLinkRequest{Name: link}); return err },
		"List": func() error {
			_, err := s.ListShareLinks(ctx, &pb.ListShareLinksRequest{Parent: "tenants/" + tenantA.String()})
			return err
		},
		"Revoke": func() error { _, err := s.RevokeShareLink(ctx, &pb.RevokeShareLinkRequest{Name: link}); return err },
	} {
		t.Run(name, func(t *testing.T) {
			if err := call(); connect.CodeOf(err) != connect.CodePermissionDenied {
				t.Errorf("error %v, want PermissionDenied", err)
			}
		})
	}
	if len(backend.Links) != 1 || !backend.Links[id].RevokedAt.IsZero() {
		t.Error("a refused call changed the tenant's links")
	}
}
