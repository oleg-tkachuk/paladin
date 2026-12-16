package paladin_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"google.golang.org/protobuf/proto"

	datav1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/data/v1"
	"github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/data/v1/paladindatav1connect"
	"github.com/oleg-tkachuk/paladin/sdk/go/paladin"
)

type fakeShares struct {
	paladindatav1connect.UnimplementedShareLinkServiceHandler
	got []*datav1.CreateShareLinkRequest
}

func (f *fakeShares) CreateShareLink(_ context.Context, req *datav1.CreateShareLinkRequest) (*datav1.CreateShareLinkResponse, error) {
	f.got = append(f.got, proto.Clone(req).(*datav1.CreateShareLinkRequest))
	return &datav1.CreateShareLinkResponse{
		ShareLink: &datav1.ShareLink{Name: "tenants/t/shareLinks/l", Object: req.GetObject()},
		Url:       "https://share.example/s/l.secret",
	}, nil
}

func serveShares(t *testing.T, f *fakeShares) *paladin.DataPlane {
	t.Helper()
	mux := http.NewServeMux()
	server := connect.NewServer()
	paladindatav1connect.RegisterShareLinkServiceHandler(server, f)
	connecthttp.Mount(mux, server)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	p, err := paladin.Connect(paladin.Endpoints{Data: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	return p.Data
}

func TestShare(t *testing.T) {
	f := &fakeShares{}
	data := serveShares(t, f)
	ctx := context.Background()
	const object = "tenants/t/collections/c/objects/o"

	link, err := paladin.Share(ctx, data, paladin.ShareInput{Object: object, TTL: time.Hour, MaxDownloads: 3, Inline: true})
	if err != nil {
		t.Fatal(err)
	}
	if link.URL != "https://share.example/s/l.secret" || link.Link.GetObject() != object {
		t.Errorf("link = %+v", link)
	}
	if _, err := paladin.Share(ctx, data, paladin.ShareInput{Object: object, TTL: time.Minute}); err != nil {
		t.Fatal(err)
	}

	limited, unlimited := f.got[0], f.got[1]
	if limited.GetMaxDownloads() != 3 || limited.GetTtl().AsDuration() != time.Hour ||
		limited.GetContentDisposition() != datav1.ShareLinkContentDisposition_SHARE_LINK_CONTENT_DISPOSITION_INLINE {
		t.Errorf("limited request = %v", limited)
	}
	if !unlimited.GetUnlimitedDownloads() ||
		unlimited.GetContentDisposition() != datav1.ShareLinkContentDisposition_SHARE_LINK_CONTENT_DISPOSITION_UNSPECIFIED {
		t.Errorf("unlimited request = %v", unlimited)
	}
}

func TestShareRefusesBadInputBeforeCalling(t *testing.T) {
	f := &fakeShares{}
	data := serveShares(t, f)
	for in, want := range map[*paladin.ShareInput]error{
		{Object: "o"}: paladin.ErrShareTTL,
		{Object: "o", TTL: time.Hour, MaxDownloads: -1}: paladin.ErrShareDownloads,
	} {
		if _, err := paladin.Share(context.Background(), data, *in); !errors.Is(err, want) {
			t.Errorf("%+v: err = %v, want %v", *in, err, want)
		}
	}
	if len(f.got) != 0 {
		t.Errorf("sent %d requests, want none", len(f.got))
	}
}
