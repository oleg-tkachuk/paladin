package sharelink

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/oleg-tkachuk/limes"
)

type rig struct {
	t      *testing.T
	store  *memStore
	caps   *fakeCaps
	events *countEvents
	svc    *Service
	srv    *Redeemer
	tenant uuid.UUID
	object uuid.UUID
	live   bool
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, store: newMemStore(), caps: newFakeCaps(), events: &countEvents{}, tenant: uuid.NewV7(), object: uuid.NewV7(), live: true}
	svc, err := NewService(r.store, r.caps, r.events, Defaults, "https://share.example")
	if err != nil {
		t.Fatal(err)
	}
	r.svc = svc
	r.store.objects[r.object] = PinnedObject{
		Available: true, ContentType: "application/pdf", SizeBytes: 1 << 20,
		CollectionID: uuid.NewV7(), Collection: "reports", Key: "2026/q3.pdf",
	}
	r.srv = NewRedeemer(svc, RedeemDeps{
		Presign:    fakePresigner{},
		ActAs:      func(ctx context.Context, _ uuid.UUID) context.Context { return ctx },
		TenantLive: func(context.Context, uuid.UUID) (bool, error) { return r.live, nil },
	})
	return r
}

func (r *rig) obj() Object {
	o := r.store.objects[r.object]
	return Object{
		TenantID: r.tenant, CollectionID: o.CollectionID, Collection: o.Collection, ID: r.object, Key: o.Key,
		ResourceURI: "obj://" + o.Key, ContentType: o.ContentType, Available: true,
	}
}

func (r *rig) create(req Request, by Creator) (Link, string) {
	r.t.Helper()
	if req.TTL == 0 {
		req.TTL = time.Hour
	}
	l, u, err := r.svc.Create(context.Background(), r.obj(), by, req)
	if err != nil {
		r.t.Fatalf("create: %v", err)
	}
	return l, u
}

func (r *rig) do(method, rawURL string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	u, _ := url.Parse(rawURL)
	req := httptest.NewRequestWithContext(context.Background(), method, u.Path, nil)
	req.RemoteAddr = "203.0.113.7:4444"
	for _, c := range cookies {
		req.AddCookie(c)
	}
	w := httptest.NewRecorder()
	r.srv.ServeHTTP(w, req)
	return w
}

func sessionCookie(w *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range w.Result().Cookies() {
		if c.Name == SessionCookie {
			return c
		}
	}
	return nil
}

func TestLimitedLinkServesItsDownloadsThenGoes(t *testing.T) {
	r := newRig(t)
	l, u := r.create(Request{MaxDownloads: 2}, Creator{Subject: "alice"})

	if w := r.do(http.MethodGet, u); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "<form method=\"post\">") {
		t.Fatalf("GET on a limited link: %d %q, want the interstitial", w.Code, w.Body.String())
	}
	if n, _ := r.caps.Downloads(context.Background(), l.CapabilityID); n != 0 {
		t.Fatalf("the interstitial charged %d downloads", n)
	}
	if w := r.do(http.MethodHead, u); w.Code != http.StatusOK || w.Header().Get("Content-Length") != "1048576" {
		t.Fatalf("HEAD: %d, length %q", w.Code, w.Header().Get("Content-Length"))
	}
	for i := range 2 {
		w := r.do(http.MethodPost, u)
		if w.Code != http.StatusFound || !strings.HasPrefix(w.Header().Get("Location"), "https://store.example/") {
			t.Fatalf("POST %d: %d %q, want a redirect to the store", i+1, w.Code, w.Header().Get("Location"))
		}
		c := sessionCookie(w)
		if c == nil || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode {
			t.Fatalf("POST %d: session cookie %+v", i+1, c)
		}
	}
	if w := r.do(http.MethodPost, u); w.Code != http.StatusGone {
		t.Fatalf("third POST: %d, want 410", w.Code)
	}
	v, err := r.svc.Get(context.Background(), l.ID)
	if err != nil {
		t.Fatal(err)
	}
	if v.Downloads != 2 || v.State != StateExhausted {
		t.Fatalf("after the limit: downloads %d, state %s", v.Downloads, v.State)
	}
	if r.events.exhausted != 1 || r.events.created != 1 {
		t.Fatalf("events: %+v", r.events)
	}
}

func TestTenantQuotaCeilsLiveLinks(t *testing.T) {
	r := newRig(t)
	one := int64(1)
	r.store.ceiling = &one
	l, _ := r.create(Request{MaxDownloads: 1}, Creator{Subject: "alice"})
	if _, _, err := r.svc.Create(context.Background(), r.obj(), Creator{Subject: "alice"}, Request{TTL: time.Hour, MaxDownloads: 1}); !errors.Is(err, ErrQuota) {
		t.Fatalf("second link under a quota of 1: %v, want ErrQuota", err)
	}
	if _, err := r.svc.Revoke(context.Background(), l.ID, "done", "alice"); err != nil {
		t.Fatal(err)
	}
	r.create(Request{MaxDownloads: 1}, Creator{Subject: "alice"})

	zero := int64(0)
	r.store.ceiling = &zero
	if _, _, err := r.svc.Create(context.Background(), r.obj(), Creator{Subject: "alice"}, Request{TTL: time.Hour, MaxDownloads: 1}); !errors.Is(err, ErrQuota) {
		t.Fatalf("a quota of 0: %v, want ErrQuota", err)
	}
}

func TestOverBudgetHoldsTheLinkWithoutSpendingIt(t *testing.T) {
	r := newRig(t)
	l, u := r.create(Request{MaxDownloads: 1}, Creator{Subject: "alice"})
	r.caps.broke = true
	if w := r.do(http.MethodPost, u); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("POST over budget: %d, want 503", w.Code)
	}
	v, err := r.svc.Get(context.Background(), l.ID)
	if err != nil {
		t.Fatal(err)
	}
	if v.Downloads != 0 || v.State != StateActive {
		t.Fatalf("over budget: downloads %d, state %s; the link must stay unspent", v.Downloads, v.State)
	}
	r.caps.broke = false
	if w := r.do(http.MethodPost, u); w.Code != http.StatusFound {
		t.Fatalf("POST once the budget allows: %d, want 302", w.Code)
	}
}

func TestSessionResumesWithoutACharge(t *testing.T) {
	r := newRig(t)
	l, u := r.create(Request{MaxDownloads: 1}, Creator{Subject: "alice"})
	first := r.do(http.MethodPost, u)
	c := sessionCookie(first)
	if first.Code != http.StatusFound || c == nil {
		t.Fatalf("first POST: %d", first.Code)
	}
	for range 3 {
		if w := r.do(http.MethodGet, u, c); w.Code != http.StatusFound {
			t.Fatalf("resume in the session: %d, want 302", w.Code)
		}
	}
	if n, _ := r.caps.Downloads(context.Background(), l.CapabilityID); n != 1 {
		t.Fatalf("resumes charged: %d downloads", n)
	}
	if _, err := r.svc.Revoke(context.Background(), l.ID, ReasonCaller, "alice"); err != nil {
		t.Fatal(err)
	}
	if w := r.do(http.MethodGet, u, c); w.Code != http.StatusGone {
		t.Fatalf("session after revoke: %d, want 410", w.Code)
	}
}

func TestUnknownAndWrongSecretLookAlike(t *testing.T) {
	r := newRig(t)
	l, u := r.create(Request{}, Creator{Subject: "alice"})
	other, _, _ := NewSecret()
	wrong := r.do(http.MethodGet, URL("https://share.example", l.ID, other))
	unknown := r.do(http.MethodGet, URL("https://share.example", uuid.NewV7(), other))
	malformed := r.do(http.MethodGet, "https://share.example/s/nope")
	for name, w := range map[string]*httptest.ResponseRecorder{"wrong": wrong, "unknown": unknown, "malformed": malformed} {
		if w.Code != http.StatusNotFound {
			t.Errorf("%s secret: %d, want 404", name, w.Code)
		}
	}
	if wrong.Body.String() != unknown.Body.String() || wrong.Body.String() != malformed.Body.String() {
		t.Error("the 404 bodies differ")
	}
	if w := r.do(http.MethodGet, u); w.Code != http.StatusFound {
		t.Fatalf("an unlimited link on GET: %d, want 302", w.Code)
	}
}

// An expired link says so with 410, unlike a wrong secret, and charges
// nothing.
func TestAnExpiredLinkIsGone(t *testing.T) {
	r := newRig(t)
	l, u := r.create(Request{}, Creator{Subject: "alice"})
	stored := r.store.links[l.ID]
	stored.ExpiresAt = time.Now().Add(-time.Second)
	r.store.links[l.ID] = stored
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodHead} {
		if w := r.do(method, u); w.Code != http.StatusGone {
			t.Errorf("%s on an expired link: %d, want 410", method, w.Code)
		}
	}
	if n, _ := r.caps.Downloads(context.Background(), l.CapabilityID); n != 0 {
		t.Errorf("an expired link charged %d downloads", n)
	}
}

func TestPageHeaders(t *testing.T) {
	r := newRig(t)
	_, u := r.create(Request{MaxDownloads: 1}, Creator{Subject: "alice"})
	w := r.do(http.MethodGet, u)
	if got := w.Header().Get("Content-Security-Policy"); got != pageCSP {
		t.Errorf("CSP %q", got)
	}
	for k, want := range map[string]string{"X-Content-Type-Options": "nosniff", "Referrer-Policy": "no-referrer", "Cache-Control": "no-store"} {
		if got := w.Header().Get(k); got != want {
			t.Errorf("%s: %q, want %q", k, got, want)
		}
	}
	if len(w.Result().Cookies()) != 0 {
		t.Error("the interstitial set a cookie")
	}
}

func TestOrphanedAndFrozen(t *testing.T) {
	r := newRig(t)
	l, u := r.create(Request{}, Creator{Subject: "alice"})
	o := r.store.objects[r.object]
	o.Tainted = true
	r.store.objects[r.object] = o
	if w := r.do(http.MethodGet, u); w.Code != http.StatusGone {
		t.Fatalf("tainted object: %d, want 410", w.Code)
	}
	if v, _ := r.svc.Get(context.Background(), l.ID); v.State != StateOrphaned {
		t.Fatalf("state %s, want orphaned", v.State)
	}

	r2 := newRig(t)
	_, u2 := r2.create(Request{}, Creator{Subject: "alice"})
	r2.live = false
	if w := r2.do(http.MethodGet, u2); w.Code != http.StatusGone {
		t.Fatalf("frozen tenant: %d, want 410", w.Code)
	}
}

func TestCascadeFromTheCreatorsCapability(t *testing.T) {
	r := newRig(t)
	parent := limes.Capability{ID: uuid.NewV7(), IssuedAt: time.Now(), ExpiresAt: time.Now().Add(2 * time.Hour)}
	l, u := r.create(Request{}, Creator{Subject: "agent", Capability: &parent})
	if l.ParentCapabilityID != parent.ID {
		t.Fatalf("parent %v, want %v", l.ParentCapabilityID, parent.ID)
	}
	// The link's capability hangs under the root, not the parent: the
	// parent's revocation reaches it through the row.
	r.caps.revoked[parent.ID] = true
	if w := r.do(http.MethodGet, u); w.Code != http.StatusGone {
		t.Fatalf("after the parent's revocation: %d, want 410", w.Code)
	}
	v, _ := r.svc.Get(context.Background(), l.ID)
	if v.State != StateRevoked || v.RevokeReason != ReasonParentRevoked {
		t.Fatalf("state %s reason %q", v.State, v.RevokeReason)
	}

	r2 := newRig(t)
	l2, _ := r2.create(Request{}, Creator{Subject: "alice"})
	n, err := r2.svc.Cascade(context.Background(), []uuid.UUID{l2.RootCapabilityID}, func(ctx context.Context, _ uuid.UUID) context.Context { return ctx })
	if err != nil || n != 1 {
		t.Fatalf("cascade from the root: %d, %v", n, err)
	}
	v2, _ := r2.svc.Get(context.Background(), l2.ID)
	if v2.RevokeReason != ReasonShareRootRevoked || !r2.caps.revoked[l2.CapabilityID] {
		t.Fatalf("root cascade: reason %q, capability revoked %v", v2.RevokeReason, r2.caps.revoked[l2.CapabilityID])
	}
}

func TestCreateIsNoWiderThanTheCaller(t *testing.T) {
	r := newRig(t)
	short := limes.Capability{ID: uuid.NewV7(), IssuedAt: time.Now(), ExpiresAt: time.Now().Add(15 * time.Minute)}
	if _, _, err := r.svc.Create(context.Background(), r.obj(), Creator{Capability: &short}, Request{TTL: time.Hour}); !errors.Is(err, ErrTooWide) {
		t.Fatalf("a link longer than its capability: %v, want ErrTooWide", err)
	}
	bound := limes.Capability{ID: uuid.NewV7(), IssuedAt: time.Now(), ExpiresAt: time.Now().Add(24 * time.Hour),
		Caveats: limes.Caveats{SourceIPCIDR: []string{"10.0.0.0/8"}}}
	if _, _, err := r.svc.Create(context.Background(), r.obj(), Creator{Capability: &bound}, Request{TTL: time.Hour}); !errors.Is(err, ErrTooWide) {
		t.Fatalf("an unbound link from a bound capability: %v", err)
	}
	if _, _, err := r.svc.Create(context.Background(), r.obj(), Creator{Capability: &bound}, Request{TTL: time.Hour, SourceIPCIDR: []string{"192.168.0.0/16"}}); !errors.Is(err, ErrTooWide) {
		t.Fatalf("a range outside the capability's: %v", err)
	}
	if _, _, err := r.svc.Create(context.Background(), r.obj(), Creator{Capability: &bound}, Request{TTL: time.Hour, SourceIPCIDR: []string{"10.1.0.0/16"}}); err != nil {
		t.Fatalf("a narrower range: %v", err)
	}
	o := r.obj()
	o.ContentType = "text/html"
	if _, _, err := r.svc.Create(context.Background(), o, Creator{}, Request{TTL: time.Hour, Disposition: DispositionInline}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("inline html: %v", err)
	}
}

func TestRootRotates(t *testing.T) {
	r := newRig(t)
	l1, _ := r.create(Request{}, Creator{})
	l2, _ := r.create(Request{}, Creator{})
	if l1.RootCapabilityID != l2.RootCapabilityID || len(r.caps.rootsTTL) != 1 || r.caps.rootsTTL[0] != Defaults.RootTTL {
		t.Fatalf("one root for two links: %v %v, issued %v", l1.RootCapabilityID, l2.RootCapabilityID, r.caps.rootsTTL)
	}
	// The root is now too short for the longest link.
	r.store.roots[0].ExpiresAt = time.Now().Add(Defaults.MaxTTL / 2)
	l3, _ := r.create(Request{}, Creator{})
	if l3.RootCapabilityID == l1.RootCapabilityID {
		t.Fatal("a root shorter than max_ttl was used")
	}
}

func TestConcurrentRedemptionsKeepTheLimit(t *testing.T) {
	r := newRig(t)
	l, u := r.create(Request{MaxDownloads: 5}, Creator{})
	var wg sync.WaitGroup
	var mu sync.Mutex
	served := 0
	for range 50 {
		wg.Go(func() {
			if w := r.do(http.MethodPost, u); w.Code == http.StatusFound {
				mu.Lock()
				served++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if n, _ := r.caps.Downloads(context.Background(), l.CapabilityID); served != 5 || n != 5 {
		t.Fatalf("served %d, counted %d, want 5", served, n)
	}
}
