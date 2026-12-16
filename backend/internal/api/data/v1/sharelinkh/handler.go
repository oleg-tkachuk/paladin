// Package sharelinkh serves ShareLinkService (ADR-0053): it authorizes each
// call and hands the link's lifecycle to sharelink.Service.
package sharelinkh

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"uuid"

	"connectrpc.com/connect/v2"
	"github.com/oleg-tkachuk/limes"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/apiutil"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
	"github.com/oleg-tkachuk/paladin/backend/internal/rpcerr"
	"github.com/oleg-tkachuk/paladin/backend/internal/sharelink"
	"github.com/oleg-tkachuk/paladin/sdk/go/paladin"
)

// Objects reads the object a link is made for.
type Objects interface {
	PinnedObject(ctx context.Context, objectID uuid.UUID) (sharelink.PinnedObject, bool, error)
}

// Handler authorizes ShareLinkService calls.
type Handler struct {
	svc     *sharelink.Service
	objects Objects
	policy  cedar.Authorizer
}

// NewHandler serves svc's links, authorized by policy.
func NewHandler(svc *sharelink.Service, objects Objects, policy cedar.Authorizer) *Handler {
	return &Handler{svc: svc, objects: objects, policy: policy}
}

// Page sizes of ListShareLinks.
const (
	defaultPageSize = 50
	maxPageSize     = 200
)

// CreateArgs is a CreateShareLink request, its object name parsed.
type CreateArgs struct {
	Collection string
	ObjectID   string
	Request    sharelink.Request
}

// Create makes a link and returns it with its URL, which is never shown again.
func (h *Handler) Create(ctx context.Context, args CreateArgs) (sharelink.View, string, error) {
	tenantID, p, err := apiutil.ActingContext(ctx)
	if err != nil {
		return sharelink.View{}, "", err
	}
	objectID, err := uuid.Parse(args.ObjectID)
	if err != nil {
		return sharelink.View{}, "", rpcerr.New(connect.CodeInvalidArgument, fmt.Errorf("object id: %w", err))
	}
	obj, found, err := h.objects.PinnedObject(ctx, objectID)
	if err != nil {
		return sharelink.View{}, "", rpcerr.New(connect.CodeInternal, fmt.Errorf("look up object: %w", err))
	}
	if !found || obj.Collection != args.Collection {
		return sharelink.View{}, "", connect.NewError(connect.CodeNotFound, "object not found")
	}
	uri := paladin.ObjectResource(tenantID.String(), obj.Collection, obj.Key)
	// The link grants get on the object, so the caller must hold it; a
	// capability also needs share on it, asserted last so the request
	// authorizes under it.
	if err := auth.AssertCapabilityOpOnObject(ctx, limes.OpGet, uri, obj.Tainted); err != nil {
		return sharelink.View{}, "", err
	}
	creator := sharelink.Creator{Subject: p.Subject}
	if c, ok := auth.CapabilityFromContext(ctx); ok {
		if err := auth.AssertCapabilityOp(ctx, limes.OpShare, uri); err != nil {
			return sharelink.View{}, "", err
		}
		creator.Capability = c
	}
	rc := cedar.RequestContext{
		SizeBytes:         obj.SizeBytes,
		ContentType:       obj.ContentType,
		ShareTTLSeconds:   int64(args.Request.TTL / time.Second),
		ShareMaxDownloads: args.Request.MaxDownloads,
		ShareUnlimited:    args.Request.MaxDownloads == 0,
	}
	if err := h.authorize(ctx, p, tenantID, obj, cedar.ActionCreateShareLink, rc); err != nil {
		return sharelink.View{}, "", err
	}
	link, url, err := h.svc.Create(ctx, sharelink.Object{
		TenantID: tenantID, CollectionID: obj.CollectionID, Collection: obj.Collection,
		ID: objectID, Key: obj.Key, ResourceURI: uri, ContentType: obj.ContentType,
		VersionID: obj.CurrentVersionID, BytesWrittenAt: obj.BytesWrittenAt,
		Available: obj.Available, Tainted: obj.Tainted,
	}, creator, args.Request)
	if err != nil {
		return sharelink.View{}, "", mapError(err)
	}
	apiutil.StashResource(ctx, Name(tenantID, link.ID))
	return sharelink.View{Link: link, State: sharelink.StateActive}, url, nil
}

// Get reads one link.
func (h *Handler) Get(ctx context.Context, id string) (sharelink.View, error) {
	tenantID, p, err := apiutil.ActingContext(ctx)
	if err != nil {
		return sharelink.View{}, err
	}
	linkID, err := parseID(id)
	if err != nil {
		return sharelink.View{}, err
	}
	v, err := h.svc.Get(ctx, linkID)
	if err != nil {
		return sharelink.View{}, mapError(err)
	}
	if err := auth.AssertCapabilityOp(ctx, limes.OpList, linkURI(tenantID, v.Link)); err != nil {
		return sharelink.View{}, err
	}
	if err := h.authorizeLink(ctx, p, tenantID, v.Link, cedar.ActionListShareLinks); err != nil {
		return sharelink.View{}, err
	}
	return v, nil
}

// ListArgs is a ListShareLinks request, its names parsed.
type ListArgs struct {
	Collection string // "": the whole tenant
	ObjectID   string // "": every object
	States     []sharelink.State
	PageSize   int
	PageToken  string
}

// List reads a page of the tenant's links and the token of the next.
func (h *Handler) List(ctx context.Context, args ListArgs) ([]sharelink.View, string, error) {
	tenantID, p, err := apiutil.ActingContext(ctx)
	if err != nil {
		return nil, "", err
	}
	q := sharelink.ListQuery{TenantID: tenantID, States: args.States, Limit: pageSize(args.PageSize)}
	resource := &cedar.Resource{TenantID: tenantID}
	// The URI that bounds the listing for a capability; the whole tenant's
	// is none, which only an unrestricted capability passes.
	scope := ""
	switch {
	case args.ObjectID != "":
		objectID, err := uuid.Parse(args.ObjectID)
		if err != nil {
			return nil, "", rpcerr.New(connect.CodeInvalidArgument, fmt.Errorf("object id: %w", err))
		}
		obj, found, err := h.objects.PinnedObject(ctx, objectID)
		if err != nil {
			return nil, "", rpcerr.New(connect.CodeInternal, fmt.Errorf("look up object: %w", err))
		}
		if !found || (args.Collection != "" && obj.Collection != args.Collection) {
			return nil, "", connect.NewError(connect.CodeNotFound, "object not found")
		}
		q.ObjectID = objectID
		resource = &cedar.Resource{TenantID: tenantID, Collection: obj.Collection, Key: obj.Key}
		scope = paladin.ObjectResource(tenantID.String(), obj.Collection, obj.Key)
	case args.Collection != "":
		resource = &cedar.Resource{TenantID: tenantID, Collection: args.Collection}
		scope = paladin.ObjectResource(tenantID.String(), args.Collection, "")
	}
	if err := auth.AssertCapabilityOp(ctx, limes.OpList, scope); err != nil {
		return nil, "", err
	}
	if err := apiutil.Decide(ctx, h.policy, apiutil.CedarPrincipal(p), cedar.ActionListShareLinks, resource, cedar.RequestContext{}); err != nil {
		return nil, "", err
	}
	if args.PageToken != "" {
		c, err := decodeToken(args.PageToken)
		if err != nil {
			return nil, "", err
		}
		q.After = &c
	}
	views, next, err := h.svc.List(ctx, q)
	if err != nil {
		return nil, "", mapError(err)
	}
	// A collection filter with no object one is applied here: the rows name
	// their collection, the query its id, which the handler does not read.
	if args.Collection != "" && args.ObjectID == "" {
		kept := views[:0]
		for _, v := range views {
			if v.Collection == args.Collection {
				kept = append(kept, v)
			}
		}
		views = kept
	}
	token := ""
	if next != nil {
		token = encodeToken(*next)
	}
	return views, token, nil
}

// linkURI is the capability resource URI of the object a link serves.
func linkURI(tenantID uuid.UUID, l sharelink.Link) string {
	return paladin.ObjectResource(tenantID.String(), l.Collection, l.ObjectKey)
}

// Revoke ends a link.
func (h *Handler) Revoke(ctx context.Context, id string) (sharelink.View, error) {
	tenantID, p, err := apiutil.ActingContext(ctx)
	if err != nil {
		return sharelink.View{}, err
	}
	linkID, err := parseID(id)
	if err != nil {
		return sharelink.View{}, err
	}
	current, err := h.svc.Get(ctx, linkID)
	if err != nil {
		return sharelink.View{}, mapError(err)
	}
	if err := auth.AssertCapabilityOp(ctx, limes.OpShare, linkURI(tenantID, current.Link)); err != nil {
		return sharelink.View{}, err
	}
	if err := h.authorizeLink(ctx, p, tenantID, current.Link, cedar.ActionRevokeShareLink); err != nil {
		return sharelink.View{}, err
	}
	v, err := h.svc.Revoke(ctx, linkID, sharelink.ReasonCaller, p.Subject)
	if err != nil {
		return sharelink.View{}, mapError(err)
	}
	apiutil.StashResource(ctx, Name(tenantID, linkID))
	return v, nil
}

func (h *Handler) authorize(ctx context.Context, p *auth.Principal, tenantID uuid.UUID, obj sharelink.PinnedObject, action cedar.Action, rc cedar.RequestContext) error {
	return apiutil.Decide(ctx, h.policy, apiutil.CedarPrincipal(p), action,
		&cedar.Resource{TenantID: tenantID, Collection: obj.Collection, Key: obj.Key}, rc)
}

func (h *Handler) authorizeLink(ctx context.Context, p *auth.Principal, tenantID uuid.UUID, l sharelink.Link, action cedar.Action) error {
	return h.authorize(ctx, p, tenantID, sharelink.PinnedObject{Collection: l.Collection, Key: l.ObjectKey}, action, cedar.RequestContext{})
}

// Name is a link's resource name.
func Name(tenantID, id uuid.UUID) string {
	return "tenants/" + tenantID.String() + "/shareLinks/" + id.String()
}

// ParseName splits "tenants/{tenant}/shareLinks/{id}".
func ParseName(name string) (tenant, id string, err error) {
	rest, ok := strings.CutPrefix(name, "tenants/")
	if ok {
		var found bool
		tenant, id, found = strings.Cut(rest, "/shareLinks/")
		if found && tenant != "" && id != "" && !strings.Contains(id, "/") {
			return tenant, id, nil
		}
	}
	return "", "", connect.Errorf(connect.CodeInvalidArgument,
		"share link name %q: want tenants/{tenant}/shareLinks/{id}", name)
}

func parseID(s string) (uuid.UUID, error) {
	id, err := uuid.Parse(s)
	if err != nil {
		return uuid.Nil(), rpcerr.New(connect.CodeInvalidArgument, fmt.Errorf("share link id: %w", err))
	}
	return id, nil
}

func pageSize(n int) int {
	switch {
	case n <= 0:
		return defaultPageSize
	case n > maxPageSize:
		return maxPageSize
	}
	return n
}

func encodeToken(c sharelink.Cursor) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(c.CreatedAt.UnixMicro(), 10) + "." + c.ID.String()))
}

func decodeToken(s string) (sharelink.Cursor, error) {
	bad := connect.NewError(connect.CodeInvalidArgument, "page_token is not one this listing returned")
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return sharelink.Cursor{}, bad
	}
	at, idPart, ok := strings.Cut(string(b), ".")
	if !ok {
		return sharelink.Cursor{}, bad
	}
	micros, err := strconv.ParseInt(at, 10, 64)
	if err != nil {
		return sharelink.Cursor{}, bad
	}
	id, err := uuid.Parse(idPart)
	if err != nil {
		return sharelink.Cursor{}, bad
	}
	return sharelink.Cursor{CreatedAt: time.UnixMicro(micros).UTC(), ID: id}, nil
}

// mapError answers a service error by its kind.
func mapError(err error) error {
	switch {
	case errors.Is(err, sharelink.ErrNotFound):
		return connect.NewError(connect.CodeNotFound, err.Error()).WithCause(err)
	case errors.Is(err, sharelink.ErrInvalid):
		return connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
	case errors.Is(err, sharelink.ErrTooWide):
		return connect.NewError(connect.CodePermissionDenied, err.Error()).WithCause(err)
	case errors.Is(err, sharelink.ErrQuota):
		return connect.NewError(connect.CodeResourceExhausted, err.Error()).WithCause(err)
	case errors.Is(err, sharelink.ErrObjectUnavailable):
		return connect.NewError(connect.CodeFailedPrecondition, err.Error()).WithCause(err)
	}
	return apiutil.MapError(err)
}
