package sharelink

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/oleg-tkachuk/limes"
)

// Errors a Service returns, for the handlers to answer by.
var (
	// ErrNotFound is a link that is not there, or not the caller's to see.
	ErrNotFound = errors.New("share link not found")
	// ErrTooWide is a link wider than the capability that asked for it.
	ErrTooWide = errors.New("share link wider than its creator")
	// ErrQuota is a tenant at its share_links_active quota: its quota's
	// max_share_links_active, else limits.share.max_active.
	ErrQuota = errors.New("share links quota reached")
	// ErrObjectUnavailable is an object no link can be made for: not
	// AVAILABLE, or tainted.
	ErrObjectUnavailable = errors.New("object cannot be shared")
)

// TxHook runs on the transaction a change commits on, so an event it records
// commits with the change.
type TxHook func(ctx context.Context, tx pgx.Tx) error

// Link is a share link as its row holds it.
type Link struct {
	ID                 uuid.UUID
	TenantID           uuid.UUID
	CollectionID       uuid.UUID
	Collection         string
	ObjectID           uuid.UUID
	ObjectKey          string
	VersionID          uuid.UUID // Nil: none pinned
	BytesWrittenAt     time.Time // zero: none pinned
	CapabilityID       uuid.UUID
	RootCapabilityID   uuid.UUID
	ParentCapabilityID uuid.UUID // Nil: made with no capability
	SecretHash         []byte
	CreatedBy          string
	CreatedAt          time.Time
	MaxDownloads       int64 // 0: unlimited
	SourceIPCIDR       []string
	Disposition        string
	Note               string
	RevokeReason       string
	// VersionCurrent reports whether the object still reads as the version
	// the link serves; a link keeps serving its version after a newer one
	// becomes current (ADR-0054).
	VersionCurrent bool
	Marks
}

// Limited reports whether the link has a download limit.
func (l Link) Limited() bool { return l.MaxDownloads > 0 }

// Root is a share root on record.
type Root struct {
	CapabilityID uuid.UUID
	TenantID     uuid.UUID
	ExpiresAt    time.Time
}

// LinkRef names a link a revocation cascades to.
type LinkRef struct {
	ID, TenantID, CapabilityID uuid.UUID
	ByRoot                     bool
}

// ListQuery selects a page of a tenant's links, newest first.
type ListQuery struct {
	TenantID   uuid.UUID
	Collection string    // "": any; a collection's name in the tenant
	ObjectID   uuid.UUID // Nil: any
	States     []State   // empty: any
	After      *Cursor
	Limit      int
	Now        time.Time
}

// Cursor is the keyset position after the last link of a page.
type Cursor struct {
	CreatedAt time.Time
	ID        uuid.UUID
}

// PinnedVersion is what the store found of the version a link pinned.
type PinnedVersion int

const (
	// VersionNotAsked: the read named no version, as a link made on an
	// object written before versions, or a link's creation, does.
	VersionNotAsked PinnedVersion = iota
	// VersionWithBytes: the version is AVAILABLE with a key of its own,
	// which StorageKey then names (ADR-0054).
	VersionWithBytes
	// VersionWithoutKey: the version is AVAILABLE but was recorded before
	// versions had keys, so its bytes are only where the object's are.
	VersionWithoutKey
	// VersionGone: the version was deleted, or is not one of the object's
	// versions with bytes.
	VersionGone
	// VersionRewritten: the version is current, and the bytes at its key
	// were written again since its row recorded them (a write the store
	// reported after the promote), so they are not the ones it pinned.
	VersionRewritten
)

// PinnedObject is the object a redemption checks its link's pin against.
// For a version with bytes of its own, ContentType, SizeBytes and StorageKey
// are that version's; otherwise the object's current ones.
type PinnedObject struct {
	Available        bool
	Tainted          bool
	CurrentVersionID uuid.UUID
	BytesWrittenAt   time.Time
	ContentType      string
	SizeBytes        int64
	CollectionID     uuid.UUID
	Collection       string
	Key              string
	Version          PinnedVersion
	// StorageKey is where the bytes the link serves are.
	StorageKey string
}

// Serves reports whether obj still holds the bytes l was made for. A link
// serves its pinned version while that version keeps its bytes, whichever
// version the object reads as (ADR-0054, decision 12); an object in the
// trash or tainted serves nothing. A link with no version of its own to
// serve keeps the first cut's rule: the object must still read as the
// version and the bytes the link was made on.
func (l Link) Serves(obj PinnedObject) bool {
	switch {
	case !obj.Available, obj.Tainted:
		return false
	case obj.Version == VersionWithBytes:
		return true
	case obj.Version == VersionGone, obj.Version == VersionRewritten:
		return false
	case l.VersionID != uuid.Nil() && obj.CurrentVersionID != l.VersionID:
		return false
	case !l.BytesWrittenAt.IsZero() && !obj.BytesWrittenAt.Equal(l.BytesWrittenAt):
		return false
	}
	return true
}

// Session is a download session on record.
type Session struct {
	ID, TenantID, LinkID uuid.UUID
	TokenHash            Hash
	CreatedAt, ExpiresAt time.Time
}

// Store keeps links, roots and sessions. Every call but LinkTenant and
// LinksUnder runs scoped to the tenant the context acts on.
type Store interface {
	CurrentRoot(ctx context.Context, tenantID uuid.UUID, minExpiry time.Time) (Root, bool, error)
	// NewRoot runs issue under the tenant's root lock, after reading the
	// current root again: issue runs only when there still is none good for
	// minExpiry, and what it returns is recorded.
	NewRoot(ctx context.Context, tenantID uuid.UUID, minExpiry time.Time, issue func(ctx context.Context) (Root, error)) (Root, error)
	InsertLink(ctx context.Context, l Link, onTx TxHook) error
	GetLink(ctx context.Context, id uuid.UUID) (Link, error)
	ListLinks(ctx context.Context, q ListQuery) ([]Link, error)
	// CountLive is the tenant's live links and the ceiling its quota puts
	// on them (max_share_links_active): nil when it sets none.
	CountLive(ctx context.Context, tenantID uuid.UUID, now time.Time) (live int64, ceiling *int64, err error)
	// RevokeLink revokes a link and returns its row. onRevoked runs on the
	// revoke's transaction, and only when the link was not revoked already.
	RevokeLink(ctx context.Context, id uuid.UUID, reason string, now time.Time, onRevoked func(ctx context.Context, tx pgx.Tx, l Link) error) (Link, error)
	// LinksUnder reads across tenants.
	LinksUnder(ctx context.Context, capabilityIDs []uuid.UUID) ([]LinkRef, error)
	MarkOrphaned(ctx context.Context, id uuid.UUID, now time.Time) error
	MarkExhausted(ctx context.Context, id uuid.UUID, now time.Time, onTx TxHook) (bool, error)
	// LinkTenant reads before any tenant is known; ok is false for no such
	// link.
	LinkTenant(ctx context.Context, id uuid.UUID) (uuid.UUID, bool, error)
	// PinnedObject reads the object, and its version versionID unless that
	// is uuid.Nil().
	PinnedObject(ctx context.Context, objectID, versionID uuid.UUID) (PinnedObject, bool, error)
	InsertSession(ctx context.Context, s Session) error
	LiveSession(ctx context.Context, linkID uuid.UUID, hash Hash, now time.Time) (bool, error)
}

// LinkCaveats are what a link capability is minted with.
type LinkCaveats struct {
	ResourceURI  string
	MaxDownloads int64 // 0: unlimited
	SourceIPCIDR []string
}

// Caveats are the limes caveats of c.
func (c LinkCaveats) Caveats() limes.Caveats {
	requests := limes.RequestCeiling{Unlimited: true}
	if c.MaxDownloads > 0 {
		requests = limes.RequestCeiling{Max: c.MaxDownloads}
	}
	return limes.Caveats{
		Ops:              []limes.Op{limes.OpGet},
		ResourceURIs:     []string{c.ResourceURI},
		Requests:         requests,
		SourceIPCIDR:     slices.Clone(c.SourceIPCIDR),
		AllowTaintedRead: false,
	}
}

// Admission is a download a link's capability was charged for.
type Admission struct {
	// Count is the capability's request count after the charge.
	Count int64
}

// Capabilities is the limes side of links: roots and link capabilities, their
// revocation and their counters.
type Capabilities interface {
	IssueRoot(ctx context.Context, tenantID uuid.UUID, ttl time.Duration) (Root, error)
	// IssueLink delegates a link capability from root. The link's id is its
	// subject.
	IssueLink(ctx context.Context, root uuid.UUID, linkID uuid.UUID, c LinkCaveats, ttl time.Duration) (uuid.UUID, time.Time, error)
	Revoke(ctx context.Context, capabilityID uuid.UUID, note, actor string) error
	// IsRevoked answers for the capability and every ancestor.
	IsRevoked(ctx context.Context, capabilityID uuid.UUID) (bool, error)
	Downloads(ctx context.Context, capabilityID uuid.UUID) (int64, error)
	// Admit charges one download against the link capability and every
	// ancestor, idempotent on ref: its price against their budgets and the
	// tenant's, then its count. limes.ErrRequestLimitExceeded at the
	// count's ceiling; limes.ErrBudgetExceeded or
	// limes.ErrTenantBudgetExceeded at a budget's; limes.ErrExpired and
	// limes.ErrRevoked for a capability that no longer verifies.
	Admit(ctx context.Context, capabilityID uuid.UUID, ref string) (Admission, error)
}

// Events announces what happens to links on the transaction it happens on.
type Events interface {
	Created(ctx context.Context, tx pgx.Tx, l Link) error
	Revoked(ctx context.Context, tx pgx.Tx, l Link) error
	Exhausted(ctx context.Context, tx pgx.Tx, l Link) error
}

// noEvents announces nothing.
type noEvents struct{}

func (noEvents) Created(context.Context, pgx.Tx, Link) error   { return nil }
func (noEvents) Revoked(context.Context, pgx.Tx, Link) error   { return nil }
func (noEvents) Exhausted(context.Context, pgx.Tx, Link) error { return nil }

// Service is the share link lifecycle, under the handlers that authorize it.
type Service struct {
	store   Store
	caps    Capabilities
	events  Events
	limits  Limits
	baseURL string
	now     func() time.Time
}

// NewService builds a Service whose links live under baseURL
// (share.public_url). events may be nil.
func NewService(store Store, caps Capabilities, events Events, limits Limits, baseURL string) (*Service, error) {
	if err := limits.Validate(); err != nil {
		return nil, err
	}
	if baseURL == "" {
		return nil, errors.New("sharelink: share.public_url is required")
	}
	if events == nil {
		events = noEvents{}
	}
	return &Service{store: store, caps: caps, events: events, limits: limits, baseURL: baseURL, now: time.Now}, nil
}

// WithClock runs the service on now. For tests.
func (s *Service) WithClock(now func() time.Time) *Service { s.now = now; return s }

// Limits are the service's limits.
func (s *Service) Limits() Limits { return s.limits }

// Object is the object a link is made for, as the handler read it.
type Object struct {
	TenantID       uuid.UUID
	CollectionID   uuid.UUID
	Collection     string
	ID             uuid.UUID
	Key            string
	ResourceURI    string
	ContentType    string
	VersionID      uuid.UUID
	BytesWrittenAt time.Time
	Available      bool
	Tainted        bool
}

// Creator is who asks for a link.
type Creator struct {
	Subject string
	// Capability is the capability the request presented, if any: the link
	// may be no wider, and is revoked with it.
	Capability *limes.Capability
}

// Create makes a link for obj. The URL is returned once.
func (s *Service) Create(ctx context.Context, obj Object, by Creator, req Request) (Link, string, error) {
	if !obj.Available || obj.Tainted {
		return Link{}, "", ErrObjectUnavailable
	}
	if req.Disposition == "" {
		req.Disposition = DispositionAttachment
	}
	if err := req.Check(s.limits, obj.ContentType); err != nil {
		return Link{}, "", err
	}
	var parent uuid.UUID
	if c := by.Capability; c != nil {
		if err := narrows(*c, req); err != nil {
			return Link{}, "", err
		}
		parent = c.ID
	}
	now := s.now().UTC()
	live, ceiling, err := s.store.CountLive(ctx, obj.TenantID, now)
	if err != nil {
		return Link{}, "", fmt.Errorf("count live share links: %w", err)
	}
	limit := s.limits.MaxActive
	if ceiling != nil {
		limit = *ceiling
	}
	if live >= limit {
		return Link{}, "", fmt.Errorf("%w: %d of %d", ErrQuota, live, limit)
	}
	root, err := s.root(ctx, obj.TenantID, now)
	if err != nil {
		return Link{}, "", err
	}
	secret, hash, err := NewSecret()
	if err != nil {
		return Link{}, "", err
	}
	id := uuid.NewV7()
	capID, expiresAt, err := s.caps.IssueLink(ctx, root.CapabilityID, id, LinkCaveats{
		ResourceURI:  obj.ResourceURI,
		MaxDownloads: req.MaxDownloads,
		SourceIPCIDR: req.SourceIPCIDR,
	}, req.TTL)
	if err != nil {
		return Link{}, "", fmt.Errorf("issue link capability: %w", err)
	}
	l := Link{
		ID: id, TenantID: obj.TenantID, CollectionID: obj.CollectionID, Collection: obj.Collection,
		ObjectID: obj.ID, ObjectKey: obj.Key, VersionID: obj.VersionID, BytesWrittenAt: obj.BytesWrittenAt,
		VersionCurrent: true,
		CapabilityID:   capID, RootCapabilityID: root.CapabilityID, ParentCapabilityID: parent,
		SecretHash: hash[:], CreatedBy: by.Subject, CreatedAt: now,
		MaxDownloads: req.MaxDownloads, SourceIPCIDR: req.SourceIPCIDR,
		Disposition: req.Disposition, Note: req.Note,
		Marks: Marks{ExpiresAt: expiresAt},
	}
	if err := s.store.InsertLink(ctx, l, func(ctx context.Context, tx pgx.Tx) error {
		return s.events.Created(ctx, tx, l)
	}); err != nil {
		// The capability is useless without its row; revoke it so it does
		// not stay live on record.
		_ = s.caps.Revoke(context.WithoutCancel(ctx), capID, "share link not recorded", by.Subject)
		return Link{}, "", fmt.Errorf("record share link: %w", err)
	}
	return l, URL(s.baseURL, id, secret), nil
}

// narrows refuses a link wider than the capability asking for it: a TTL
// longer than the capability's own lifetime, or an IP range outside its own.
func narrows(c limes.Capability, req Request) error {
	if life := c.ExpiresAt.Sub(c.IssuedAt); life > 0 && req.TTL > life {
		return fmt.Errorf("%w: ttl %s is longer than the capability's lifetime %s", ErrTooWide, req.TTL, life)
	}
	if len(c.Caveats.SourceIPCIDR) == 0 {
		return nil
	}
	if len(req.SourceIPCIDR) == 0 {
		return fmt.Errorf("%w: the capability is bound to %v and the link to no range", ErrTooWide, c.Caveats.SourceIPCIDR)
	}
	for _, child := range req.SourceIPCIDR {
		if !withinAny(child, c.Caveats.SourceIPCIDR) {
			return fmt.Errorf("%w: source_ip_cidr %s is outside the capability's %v", ErrTooWide, child, c.Caveats.SourceIPCIDR)
		}
	}
	return nil
}

// root is the tenant's share root good for a link of the longest TTL,
// issuing a new one when none is.
func (s *Service) root(ctx context.Context, tenantID uuid.UUID, now time.Time) (Root, error) {
	minExpiry := now.Add(s.limits.MaxTTL)
	r, ok, err := s.store.CurrentRoot(ctx, tenantID, minExpiry)
	if err != nil {
		return Root{}, fmt.Errorf("read share root: %w", err)
	}
	if ok {
		return r, nil
	}
	r, err = s.store.NewRoot(ctx, tenantID, minExpiry, func(ctx context.Context) (Root, error) {
		return s.caps.IssueRoot(ctx, tenantID, s.limits.RootTTL)
	})
	if err != nil {
		return Root{}, fmt.Errorf("issue share root: %w", err)
	}
	return r, nil
}

// View is a link with its downloads, as Get and List answer.
type View struct {
	Link
	Downloads int64
	State     State
}

// Get reads one link.
func (s *Service) Get(ctx context.Context, id uuid.UUID) (View, error) {
	l, err := s.store.GetLink(ctx, id)
	if err != nil {
		return View{}, err
	}
	return s.view(ctx, l)
}

func (s *Service) view(ctx context.Context, l Link) (View, error) {
	n, err := s.caps.Downloads(ctx, l.CapabilityID)
	if err != nil {
		return View{}, fmt.Errorf("read downloads of share link %s: %w", l.ID, err)
	}
	return View{Link: l, Downloads: n, State: l.StateAt(s.now())}, nil
}

// List reads a page of links and the cursor after it; nil when it is the
// last page.
func (s *Service) List(ctx context.Context, q ListQuery) ([]View, *Cursor, error) {
	q.Now = s.now().UTC()
	limit := q.Limit
	q.Limit = limit + 1
	links, err := s.store.ListLinks(ctx, q)
	if err != nil {
		return nil, nil, err
	}
	var next *Cursor
	if len(links) > limit {
		links = links[:limit]
		last := links[len(links)-1]
		next = &Cursor{CreatedAt: last.CreatedAt, ID: last.ID}
	}
	out := make([]View, 0, len(links))
	for _, l := range links {
		v, err := s.view(ctx, l)
		if err != nil {
			return nil, nil, err
		}
		out = append(out, v)
	}
	return out, next, nil
}

// Revoke ends a link and its capability. Revoking a revoked link returns it
// unchanged.
func (s *Service) Revoke(ctx context.Context, id uuid.UUID, reason, actor string) (View, error) {
	l, err := s.revoke(ctx, id, reason, actor)
	if err != nil {
		return View{}, err
	}
	return s.view(ctx, l)
}

func (s *Service) revoke(ctx context.Context, id uuid.UUID, reason, actor string) (Link, error) {
	l, err := s.store.RevokeLink(ctx, id, reason, s.now().UTC(), s.events.Revoked)
	if err != nil {
		return Link{}, err
	}
	// The capability is revoked on a repeat too, so a revoke retried after
	// the capability's revocation failed finishes it.
	if err := s.caps.Revoke(ctx, l.CapabilityID, "share link revoked: "+l.RevokeReason, actor); err != nil {
		return Link{}, fmt.Errorf("revoke share link capability: %w", err)
	}
	return l, nil
}

// Cascade revokes the links made under, or from, the capabilities a
// revocation named. It reads across tenants and revokes each link in its own.
func (s *Service) Cascade(ctx context.Context, revoked []uuid.UUID, scopeTo func(context.Context, uuid.UUID) context.Context) (int, error) {
	if len(revoked) == 0 {
		return 0, nil
	}
	refs, err := s.store.LinksUnder(ctx, revoked)
	if err != nil {
		return 0, fmt.Errorf("find share links under revoked capabilities: %w", err)
	}
	var errs []error
	n := 0
	for _, r := range refs {
		reason := ReasonParentRevoked
		if r.ByRoot {
			reason = ReasonShareRootRevoked
		}
		if _, err := s.revoke(scopeTo(ctx, r.TenantID), r.ID, reason, "paladin:share-link-cascade"); err != nil && !errors.Is(err, ErrNotFound) {
			errs = append(errs, err)
			continue
		}
		n++
	}
	return n, errors.Join(errs...)
}

// withinAny reports whether the range child lies inside one of parents.
func withinAny(child string, parents []string) bool {
	in, err := netip.ParsePrefix(child)
	if err != nil {
		return false
	}
	for _, p := range parents {
		out, err := netip.ParsePrefix(p)
		if err != nil {
			continue
		}
		if out.Addr().Is4() == in.Addr().Is4() && out.Bits() <= in.Bits() && out.Contains(in.Addr()) {
			return true
		}
	}
	return false
}
