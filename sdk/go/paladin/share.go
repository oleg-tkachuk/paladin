package paladin

import (
	"context"
	"errors"
	"time"

	datav1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/data/v1"
	"google.golang.org/protobuf/types/known/durationpb"
)

// Errors from Share.
var (
	ErrShareTTL       = errors.New("paladin: a share link needs a positive TTL")
	ErrShareDownloads = errors.New("paladin: max downloads must not be negative")
)

// ShareInput describes one share link: a URL anyone holding it can download
// the object's current version through, until it expires, runs out of
// downloads or is revoked.
type ShareInput struct {
	Object string // tenants/{tenant}/collections/{collection}/objects/{id}
	TTL    time.Duration
	// MaxDownloads caps the downloads the link serves; 0 is unlimited.
	MaxDownloads int64
	// Inline asks the browser to show the object instead of saving it. The
	// server refuses it for types a browser would run, such as HTML.
	Inline       bool
	SourceIPCIDR []string
	Note         string
}

// ShareLink is a created link: its record and its URL. The URL holds the
// link's secret and is returned only here; the server keeps only its hash.
type ShareLink struct {
	Link *datav1.ShareLink
	URL  string
}

// Share creates a share link for an object.
func Share(ctx context.Context, data *DataPlane, in ShareInput) (*ShareLink, error) {
	if in.TTL <= 0 {
		return nil, ErrShareTTL
	}
	if in.MaxDownloads < 0 {
		return nil, ErrShareDownloads
	}
	req := &datav1.CreateShareLinkRequest{
		Object:       in.Object,
		Ttl:          durationpb.New(in.TTL),
		SourceIpCidr: in.SourceIPCIDR,
		Note:         in.Note,
	}
	if in.MaxDownloads > 0 {
		req.DownloadCeiling = &datav1.CreateShareLinkRequest_MaxDownloads{MaxDownloads: in.MaxDownloads}
	} else {
		req.DownloadCeiling = &datav1.CreateShareLinkRequest_UnlimitedDownloads{UnlimitedDownloads: true}
	}
	if in.Inline {
		req.ContentDisposition = datav1.ShareLinkContentDisposition_SHARE_LINK_CONTENT_DISPOSITION_INLINE
	}
	resp, err := data.ShareLink.CreateShareLink(ctx, req)
	if err != nil {
		return nil, err
	}
	return &ShareLink{Link: resp.GetShareLink(), URL: resp.GetUrl()}, nil
}
