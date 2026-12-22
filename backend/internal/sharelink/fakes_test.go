package sharelink

import (
	"context"
	"slices"
	"sync"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/oleg-tkachuk/limes"
)

// memStore is Store in memory, one tenant's view of it.
type memStore struct {
	mu       sync.Mutex
	roots    []Root
	links    map[uuid.UUID]Link
	sessions map[Hash]Session
	objects  map[uuid.UUID]PinnedObject
	// ceiling is the tenant quota's max_share_links_active.
	ceiling *int64
}

func newMemStore() *memStore {
	return &memStore{links: map[uuid.UUID]Link{}, sessions: map[Hash]Session{}, objects: map[uuid.UUID]PinnedObject{}}
}

func (s *memStore) CurrentRoot(_ context.Context, tenantID uuid.UUID, minExpiry time.Time) (Root, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var best Root
	found := false
	for _, r := range s.roots {
		if r.TenantID == tenantID && !r.ExpiresAt.Before(minExpiry) && (!found || r.ExpiresAt.After(best.ExpiresAt)) {
			best, found = r, true
		}
	}
	return best, found, nil
}

func (s *memStore) NewRoot(ctx context.Context, tenantID uuid.UUID, minExpiry time.Time, issue func(context.Context) (Root, error)) (Root, error) {
	if r, ok, _ := s.CurrentRoot(ctx, tenantID, minExpiry); ok {
		return r, nil
	}
	r, err := issue(ctx)
	if err != nil {
		return Root{}, err
	}
	s.mu.Lock()
	s.roots = append(s.roots, r)
	s.mu.Unlock()
	return r, nil
}

func (s *memStore) InsertLink(ctx context.Context, l Link, onTx TxHook) error {
	s.mu.Lock()
	s.links[l.ID] = l
	s.mu.Unlock()
	if onTx != nil {
		return onTx(ctx, nil)
	}
	return nil
}

func (s *memStore) GetLink(_ context.Context, id uuid.UUID) (Link, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.links[id]
	if !ok {
		return Link{}, ErrNotFound
	}
	return l, nil
}

func (s *memStore) ListLinks(_ context.Context, q ListQuery) ([]Link, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Link
	for _, l := range s.links {
		if l.TenantID != q.TenantID || (q.Collection != "" && l.Collection != q.Collection) || (len(q.States) > 0 && !slices.Contains(q.States, l.StateAt(q.Now))) {
			continue
		}
		out = append(out, l)
	}
	slices.SortFunc(out, func(a, b Link) int { return b.ID.Compare(a.ID) })
	if q.After != nil {
		i := slices.IndexFunc(out, func(l Link) bool { return l.ID == q.After.ID })
		out = out[i+1:]
	}
	if len(out) > q.Limit {
		out = out[:q.Limit]
	}
	return out, nil
}

func (s *memStore) CountLive(_ context.Context, tenantID uuid.UUID, now time.Time) (int64, *int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var n int64
	for _, l := range s.links {
		if l.TenantID == tenantID && l.StateAt(now) == StateActive {
			n++
		}
	}
	return n, s.ceiling, nil
}

func (s *memStore) RevokeLink(ctx context.Context, id uuid.UUID, reason string, now time.Time, onRevoked func(context.Context, pgx.Tx, Link) error) (Link, error) {
	s.mu.Lock()
	l, ok := s.links[id]
	if !ok {
		s.mu.Unlock()
		return Link{}, ErrNotFound
	}
	changed := l.RevokedAt.IsZero()
	if changed {
		l.RevokedAt, l.RevokeReason = now, reason
		s.links[id] = l
	}
	s.mu.Unlock()
	if changed && onRevoked != nil {
		return l, onRevoked(ctx, nil, l)
	}
	return l, nil
}

func (s *memStore) LinksUnder(_ context.Context, ids []uuid.UUID) ([]LinkRef, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []LinkRef
	for _, l := range s.links {
		if !l.RevokedAt.IsZero() {
			continue
		}
		byRoot := slices.Contains(ids, l.RootCapabilityID)
		if byRoot || slices.Contains(ids, l.ParentCapabilityID) {
			out = append(out, LinkRef{ID: l.ID, TenantID: l.TenantID, CapabilityID: l.CapabilityID, ByRoot: byRoot})
		}
	}
	return out, nil
}

func (s *memStore) MarkOrphaned(_ context.Context, id uuid.UUID, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.links[id]
	if l.OrphanedAt.IsZero() {
		l.OrphanedAt = now
	}
	s.links[id] = l
	return nil
}

func (s *memStore) MarkExhausted(ctx context.Context, id uuid.UUID, now time.Time, onTx TxHook) (bool, error) {
	s.mu.Lock()
	l := s.links[id]
	if !l.ExhaustedAt.IsZero() {
		s.mu.Unlock()
		return false, nil
	}
	l.ExhaustedAt = now
	s.links[id] = l
	s.mu.Unlock()
	if onTx != nil {
		return true, onTx(ctx, nil)
	}
	return true, nil
}

func (s *memStore) LinkTenant(_ context.Context, id uuid.UUID) (uuid.UUID, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.links[id]
	return l.TenantID, ok, nil
}

// PinnedObject answers the object as stored; a test sets its Version to
// what the store would find of the pinned one.
func (s *memStore) PinnedObject(_ context.Context, id, _ uuid.UUID) (PinnedObject, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o, ok := s.objects[id]
	return o, ok, nil
}

func (s *memStore) InsertSession(_ context.Context, sess Session) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[sess.TokenHash] = sess
	return nil
}

func (s *memStore) LiveSession(_ context.Context, linkID uuid.UUID, h Hash, now time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[h]
	return ok && sess.LinkID == linkID && now.Before(sess.ExpiresAt), nil
}

// fakeCaps is Capabilities with counters in memory.
type fakeCaps struct {
	mu       sync.Mutex
	parents  map[uuid.UUID]uuid.UUID
	expiry   map[uuid.UUID]time.Time
	max      map[uuid.UUID]int64
	count    map[uuid.UUID]int64
	revoked  map[uuid.UUID]bool
	refs     map[string]bool
	rootsTTL []time.Duration
	// broke refuses every charge as a tenant budget at its ceiling does.
	broke bool
}

func newFakeCaps() *fakeCaps {
	return &fakeCaps{
		parents: map[uuid.UUID]uuid.UUID{}, expiry: map[uuid.UUID]time.Time{}, max: map[uuid.UUID]int64{},
		count: map[uuid.UUID]int64{}, revoked: map[uuid.UUID]bool{}, refs: map[string]bool{},
	}
}

func (c *fakeCaps) IssueRoot(_ context.Context, tenantID uuid.UUID, ttl time.Duration) (Root, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	id := uuid.NewV7()
	c.expiry[id] = time.Now().Add(ttl)
	c.rootsTTL = append(c.rootsTTL, ttl)
	return Root{CapabilityID: id, TenantID: tenantID, ExpiresAt: c.expiry[id]}, nil
}

func (c *fakeCaps) IssueLink(_ context.Context, root, _ uuid.UUID, lc LinkCaveats, ttl time.Duration) (uuid.UUID, time.Time, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	id := uuid.NewV7()
	c.parents[id] = root
	c.expiry[id] = time.Now().Add(ttl)
	if c.expiry[root].Before(c.expiry[id]) {
		c.expiry[id] = c.expiry[root]
	}
	c.max[id] = lc.MaxDownloads
	return id, c.expiry[id], nil
}

func (c *fakeCaps) Revoke(_ context.Context, id uuid.UUID, _, _ string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.revoked[id] = true
	return nil
}

func (c *fakeCaps) revokedLocked(id uuid.UUID) bool {
	for ; id != uuid.Nil(); id = c.parents[id] {
		if c.revoked[id] {
			return true
		}
	}
	return false
}

func (c *fakeCaps) IsRevoked(_ context.Context, id uuid.UUID) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.revokedLocked(id), nil
}

func (c *fakeCaps) Downloads(_ context.Context, id uuid.UUID) (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.count[id], nil
}

func (c *fakeCaps) Admit(_ context.Context, id uuid.UUID, ref string) (Admission, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.revokedLocked(id) {
		return Admission{}, limes.ErrRevoked
	}
	if !time.Now().Before(c.expiry[id]) {
		return Admission{}, limes.ErrExpired
	}
	if c.refs[ref] {
		return Admission{Count: c.count[id]}, nil
	}
	if c.broke {
		return Admission{}, limes.ErrTenantBudgetExceeded
	}
	if m := c.max[id]; m > 0 && c.count[id] >= m {
		return Admission{}, limes.ErrRequestLimitExceeded
	}
	c.refs[ref] = true
	c.count[id]++
	return Admission{Count: c.count[id]}, nil
}

// countEvents counts the events announced.
type countEvents struct {
	mu                          sync.Mutex
	created, revoked, exhausted int
}

func (e *countEvents) Created(context.Context, pgx.Tx, Link) error {
	e.mu.Lock()
	e.created++
	e.mu.Unlock()
	return nil
}

func (e *countEvents) Revoked(context.Context, pgx.Tx, Link) error {
	e.mu.Lock()
	e.revoked++
	e.mu.Unlock()
	return nil
}

func (e *countEvents) Exhausted(context.Context, pgx.Tx, Link) error {
	e.mu.Lock()
	e.exhausted++
	e.mu.Unlock()
	return nil
}

// fakePresigner signs nothing: the URL names the object and the key.
type fakePresigner struct{}

func (fakePresigner) PresignGet(_ context.Context, get PresignedGet) (string, error) {
	return "https://store.example/" + get.Collection + "/" + get.ObjectID.String() +
		"?key=" + get.StorageKey + "&ttl=" + get.TTL.String(), nil
}
