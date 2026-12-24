// Package sharelinktest is a sharelink.Service over memory, for the tests of
// what serves it.
package sharelinktest

import (
	"cmp"
	"context"
	"slices"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"

	"github.com/oleg-tkachuk/paladin/backend/internal/sharelink"
)

// BaseURL is the share.public_url of the services New returns.
const BaseURL = "https://share.example"

// MaxTTL is the longest TTL those services give a link.
const MaxTTL = 24 * time.Hour

// Backend is the Store and the Capabilities of a service, one tenant's view
// of each. Only what the ShareLinkService RPCs reach is implemented: another
// call panics on the nil embedded interface.
type Backend struct {
	sharelink.Store
	sharelink.Capabilities

	Links   map[uuid.UUID]sharelink.Link
	Objects map[uuid.UUID]sharelink.PinnedObject
	// Count is the downloads charged to a link capability.
	Count map[uuid.UUID]int64
	// Revoked are the capabilities revoked, by whom.
	Revoked map[uuid.UUID]string
	// Ceiling is the tenant quota's max_share_links_active; nil for none.
	Ceiling *int64
	// Err, when set, fails every call.
	Err error
}

// New returns an empty Backend and a service over it.
func New(tb testing.TB) (*Backend, *sharelink.Service) {
	tb.Helper()
	b := &Backend{
		Links: map[uuid.UUID]sharelink.Link{}, Objects: map[uuid.UUID]sharelink.PinnedObject{},
		Count: map[uuid.UUID]int64{}, Revoked: map[uuid.UUID]string{},
	}
	svc, err := sharelink.NewService(b, b, nil, sharelink.Limits{
		MaxTTL: MaxTTL, RootTTL: 2 * MaxTTL, RedirectTTL: time.Minute, SessionWindow: time.Hour,
		MinThroughput: 1, MaxRedirectTTL: time.Hour, MaxActive: 100,
	}, BaseURL)
	if err != nil {
		tb.Fatalf("share link service: %v", err)
	}
	return b, svc
}

// PinnedObject answers the object as Objects holds it.
func (b *Backend) PinnedObject(_ context.Context, objectID, _ uuid.UUID) (sharelink.PinnedObject, bool, error) {
	o, ok := b.Objects[objectID]
	return o, ok, b.Err
}

// CurrentRoot answers a root good for any link.
func (b *Backend) CurrentRoot(_ context.Context, tenantID uuid.UUID, minExpiry time.Time) (sharelink.Root, bool, error) {
	return sharelink.Root{CapabilityID: uuid.NewV7(), TenantID: tenantID, ExpiresAt: minExpiry}, true, b.Err
}

// CountLive counts the tenant's active links.
func (b *Backend) CountLive(_ context.Context, tenantID uuid.UUID, now time.Time) (int64, *int64, error) {
	var n int64
	for _, l := range b.Links {
		if l.TenantID == tenantID && l.StateAt(now) == sharelink.StateActive {
			n++
		}
	}
	return n, b.Ceiling, b.Err
}

// InsertLink records l.
func (b *Backend) InsertLink(ctx context.Context, l sharelink.Link, onTx sharelink.TxHook) error {
	if b.Err != nil {
		return b.Err
	}
	b.Links[l.ID] = l
	return onTx(ctx, nil)
}

// GetLink reads one link.
func (b *Backend) GetLink(_ context.Context, id uuid.UUID) (sharelink.Link, error) {
	if b.Err != nil {
		return sharelink.Link{}, b.Err
	}
	l, ok := b.Links[id]
	if !ok {
		return sharelink.Link{}, sharelink.ErrNotFound
	}
	return l, nil
}

// ListLinks reads a page of links, newest first.
func (b *Backend) ListLinks(_ context.Context, q sharelink.ListQuery) ([]sharelink.Link, error) {
	var out []sharelink.Link
	for _, l := range b.Links {
		if l.TenantID == q.TenantID &&
			(q.Collection == "" || l.Collection == q.Collection) &&
			(q.ObjectID == uuid.Nil() || l.ObjectID == q.ObjectID) &&
			(len(q.States) == 0 || slices.Contains(q.States, l.StateAt(q.Now))) &&
			(q.After == nil || newestFirst(cursor(l), *q.After) > 0) {
			out = append(out, l)
		}
	}
	slices.SortFunc(out, func(x, y sharelink.Link) int { return newestFirst(cursor(x), cursor(y)) })
	return out[:min(len(out), q.Limit)], b.Err
}

func cursor(l sharelink.Link) sharelink.Cursor {
	return sharelink.Cursor{CreatedAt: l.CreatedAt, ID: l.ID}
}

func newestFirst(x, y sharelink.Cursor) int {
	return cmp.Or(y.CreatedAt.Compare(x.CreatedAt), y.ID.Compare(x.ID))
}

// RevokeLink marks a link revoked, once.
func (b *Backend) RevokeLink(ctx context.Context, id uuid.UUID, reason string, now time.Time, onRevoked func(context.Context, pgx.Tx, sharelink.Link) error) (sharelink.Link, error) {
	l, err := b.GetLink(ctx, id)
	if err != nil || !l.RevokedAt.IsZero() {
		return l, err
	}
	l.RevokedAt, l.RevokeReason = now, reason
	b.Links[id] = l
	return l, onRevoked(ctx, nil, l)
}

// IssueLink answers a new capability that lives for ttl.
func (b *Backend) IssueLink(_ context.Context, _, _ uuid.UUID, _ sharelink.LinkCaveats, ttl time.Duration) (uuid.UUID, time.Time, error) {
	return uuid.NewV7(), time.Now().Add(ttl), b.Err
}

// Revoke records who revoked a capability.
func (b *Backend) Revoke(_ context.Context, capabilityID uuid.UUID, _, actor string) error {
	b.Revoked[capabilityID] = actor
	return b.Err
}

// Downloads answers Count.
func (b *Backend) Downloads(_ context.Context, capabilityID uuid.UUID) (int64, error) {
	return b.Count[capabilityID], b.Err
}
