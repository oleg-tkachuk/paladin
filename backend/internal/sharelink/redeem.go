package sharelink

import (
	"context"
	"errors"

	"html/template"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"uuid"

	"github.com/dustin/go-humanize"
	"github.com/jackc/pgx/v5"
	"github.com/oleg-tkachuk/limes"
	"go.uber.org/zap"
)

// Outcomes a redemption is audited with.
const (
	OutcomeServed    = "served"
	OutcomeResumed   = "resumed"
	OutcomePage      = "page"
	OutcomeHead      = "head"
	OutcomeExpired   = "expired"
	OutcomeExhausted = "exhausted"
	OutcomeRevoked   = "revoked"
	OutcomeOrphaned  = "orphaned"
	OutcomeNotFound  = "not_found"
	OutcomeForbidden = "forbidden"
	OutcomeLimited   = "rate_limited"
	// OutcomeOverBudget: the tenant's budget, or the share root's, cannot
	// pay for another download.
	OutcomeOverBudget = "over_budget"
	OutcomeFailed     = "failed"
)

// SessionCookie names the download-session cookie.
const SessionCookie = "paladin_download"

// Redemption is what a redemption audits: never the secret.
type Redemption struct {
	LinkID    uuid.UUID
	TenantID  uuid.UUID // Nil when no link was found
	Object    string
	Method    string
	ClientIP  string
	UserAgent string
	Outcome   string
	At        time.Time
}

// Presigner signs a GET of an object's bytes at one of its keys: the
// current version's or another version's.
type Presigner interface {
	PresignGet(ctx context.Context, get PresignedGet) (string, error)
}

// PresignedGet is the GET a redemption signs.
type PresignedGet struct {
	TenantID    uuid.UUID
	Collection  string
	ObjectID    uuid.UUID
	StorageKey  string
	TTL         time.Duration
	Disposition string
}

// RedeemDeps are what a redemption reads and writes beside the service.
type RedeemDeps struct {
	Presign Presigner
	// Audit records each redemption; it logs its own failures.
	Audit func(ctx context.Context, r Redemption)
	// ActAs scopes ctx to the link's tenant.
	ActAs func(ctx context.Context, tenantID uuid.UUID) context.Context
	// TenantLive reports whether the tenant serves links: not frozen, not
	// in the trash.
	TenantLive func(ctx context.Context, tenantID uuid.UUID) (bool, error)
	// Allow is the rate limiter: per link and per client IP. nil allows
	// everything.
	Allow func(ctx context.Context, key string) bool
	// ClientIP is the request's client address, as the listener resolved
	// it.
	ClientIP func(r *http.Request) netip.Addr
	Log      *zap.Logger
}

// Redeemer serves the share host: GET, HEAD and POST on /s/{id}.{secret}.
type Redeemer struct {
	svc  *Service
	deps RedeemDeps
}

// NewRedeemer serves svc's links.
func NewRedeemer(svc *Service, deps RedeemDeps) *Redeemer {
	if deps.Log == nil {
		deps.Log = zap.NewNop()
	}
	if deps.Audit == nil {
		deps.Audit = func(context.Context, Redemption) {}
	}
	if deps.ClientIP == nil {
		deps.ClientIP = func(r *http.Request) netip.Addr {
			ap, _ := netip.ParseAddrPort(r.RemoteAddr)
			return ap.Addr()
		}
	}
	return &Redeemer{svc: svc, deps: deps}
}

// Mount registers the redemption routes on mux.
func (h *Redeemer) Mount(mux *http.ServeMux) {
	mux.Handle(PathPrefix, h)
}

// The pages a redemption answers with. Static: nothing of the row is rendered
// beyond the file name and size, escaped.
var (
	pageTmpl = template.Must(template.New("page").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex, nofollow"><title>Download</title></head>
<body><main><h1>{{.Name}}</h1><p>{{.Size}}</p>
<form method="post"><button type="submit">Download</button></form></main></body></html>
`))
	notFoundBody = "<!DOCTYPE html>\n<html lang=\"en\"><head><meta charset=\"utf-8\"><title>Not found</title></head><body><h1>Not found</h1></body></html>\n"
	goneBody     = "<!DOCTYPE html>\n<html lang=\"en\"><head><meta charset=\"utf-8\"><title>Gone</title></head><body><h1>This link no longer works</h1></body></html>\n"
)

const pageCSP = "default-src 'none'; style-src 'self'; form-action 'self'; frame-ancestors 'none'"

// securityHeaders go on every answer of the share host.
func securityHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Security-Policy", pageCSP)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Robots-Tag", "noindex, nofollow")
}

func (h *Redeemer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	securityHeaders(w)
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodPost:
	default:
		w.Header().Set("Allow", "GET, HEAD, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rec := Redemption{
		Method:    r.Method,
		ClientIP:  h.deps.ClientIP(r).String(),
		UserAgent: r.UserAgent(),
		At:        time.Now().UTC(),
	}
	outcome := h.serve(w, r, &rec)
	rec.Outcome = outcome
	if rec.TenantID != uuid.Nil() {
		h.deps.Audit(context.WithoutCancel(h.deps.ActAs(r.Context(), rec.TenantID)), rec)
	}
	h.deps.Log.Debug("share link redeemed", zap.String("share_link_id", rec.LinkID.String()),
		zap.String("method", r.Method), zap.String("outcome", outcome))
}

func (h *Redeemer) allow(ctx context.Context, key string) bool {
	return h.deps.Allow == nil || h.deps.Allow(ctx, key)
}

func notFound(w http.ResponseWriter) string {
	writeHTML(w, http.StatusNotFound, notFoundBody)
	return OutcomeNotFound
}

func gone(w http.ResponseWriter, outcome string) string {
	writeHTML(w, http.StatusGone, goneBody)
	return outcome
}

func writeHTML(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

// serve answers the request and returns its outcome.
func (h *Redeemer) serve(w http.ResponseWriter, r *http.Request, rec *Redemption) string {
	ctx := r.Context()
	if !h.allow(ctx, "ip:"+rec.ClientIP) {
		http.Error(w, "too many requests", http.StatusTooManyRequests)
		return OutcomeLimited
	}
	token, ok := strings.CutPrefix(r.URL.Path, PathPrefix)
	if !ok {
		return notFound(w)
	}
	p, ok := ParseToken(token)
	if !ok {
		return notFound(w)
	}
	rec.LinkID = p.ID
	tenantID, found, err := h.svc.store.LinkTenant(ctx, p.ID)
	if err != nil {
		return h.failed(w, "look up share link tenant", err)
	}
	if !found {
		p.Matches(nil)
		return notFound(w)
	}
	ctx = h.deps.ActAs(ctx, tenantID)
	l, err := h.svc.store.GetLink(ctx, p.ID)
	switch {
	case errors.Is(err, ErrNotFound):
		p.Matches(nil)
		return notFound(w)
	case err != nil:
		return h.failed(w, "read share link", err)
	}
	if !p.Matches(l.SecretHash) {
		return notFound(w)
	}
	rec.TenantID = tenantID
	rec.Object = l.Collection + "/" + l.ObjectKey
	if !h.allow(ctx, "link:"+l.ID.String()) {
		http.Error(w, "too many requests", http.StatusTooManyRequests)
		return OutcomeLimited
	}
	// A download already charged resumes in its session though the link
	// has been used up since: the session's download is the one paid for.
	session := h.inSession(ctx, r, l)
	if outcome, live := h.live(ctx, l, session); !live {
		if outcome == OutcomeFailed {
			http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
			return outcome
		}
		return gone(w, outcome)
	}
	if len(l.SourceIPCIDR) > 0 && !inRanges(h.deps.ClientIP(r), l.SourceIPCIDR) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return OutcomeForbidden
	}
	obj, found, err := h.svc.store.PinnedObject(ctx, l.ObjectID, l.VersionID)
	if err != nil {
		return h.failed(w, "read pinned object", err)
	}
	if !found || !l.Serves(obj) {
		if err := h.svc.store.MarkOrphaned(ctx, l.ID, time.Now().UTC()); err != nil {
			h.deps.Log.Warn("share link not marked orphaned", zap.String("share_link_id", l.ID.String()), zap.Error(err))
		}
		return gone(w, OutcomeOrphaned)
	}
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Type", obj.ContentType)
		w.Header().Set("Content-Length", strconv.FormatInt(obj.SizeBytes, 10))
		w.WriteHeader(http.StatusOK)
		return OutcomeHead
	}
	if session {
		return h.redirect(ctx, w, l, obj, OutcomeResumed)
	}
	if l.Limited() && r.Method != http.MethodPost {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_ = pageTmpl.Execute(w, struct{ Name, Size string }{
			Name: baseName(l.ObjectKey), Size: humanize.IBytes(uint64(max(obj.SizeBytes, 0))),
		})
		return OutcomePage
	}
	return h.charge(ctx, w, r, l, obj)
}

// live reports whether the link may serve, and the outcome when it may not.
// A revocation of the capability the link was made under, or of an
// ancestor, revokes the link here too, so the cascade holds even when the
// revocation listener missed it.
func (h *Redeemer) live(ctx context.Context, l Link, inSession bool) (string, bool) {
	ok, err := h.deps.TenantLive(ctx, l.TenantID)
	if err != nil || !ok {
		return OutcomeRevoked, false
	}
	switch l.StateAt(time.Now()) {
	case StateRevoked:
		return OutcomeRevoked, false
	case StateExpired:
		return OutcomeExpired, false
	case StateExhausted:
		if !inSession {
			return OutcomeExhausted, false
		}
	case StateOrphaned:
		return OutcomeOrphaned, false
	}
	// The link's own capability answers for the share root above it, the
	// tenant-wide kill switch; the parent for the capability it was made
	// under.
	checks := []struct {
		id     uuid.UUID
		reason string
	}{{l.CapabilityID, ReasonShareRootRevoked}, {l.ParentCapabilityID, ReasonParentRevoked}}
	for _, c := range checks {
		if c.id == uuid.Nil() {
			continue
		}
		revoked, err := h.svc.caps.IsRevoked(ctx, c.id)
		if err != nil {
			h.deps.Log.Warn("share link revocation not read", zap.Error(err))
			return OutcomeFailed, false
		}
		if revoked {
			if _, err := h.svc.revoke(ctx, l.ID, c.reason, "paladin:share-link-cascade"); err != nil {
				h.deps.Log.Warn("share link not revoked with its chain", zap.Error(err))
			}
			return OutcomeRevoked, false
		}
	}
	return "", true
}

// inSession reports whether the request carries a live download session of
// this link.
func (h *Redeemer) inSession(ctx context.Context, r *http.Request, l Link) bool {
	c, err := r.Cookie(SessionCookie)
	if err != nil {
		return false
	}
	hash, ok := ParseSessionToken(c.Value)
	if !ok {
		return false
	}
	live, err := h.svc.store.LiveSession(ctx, l.ID, hash, time.Now().UTC())
	if err != nil {
		h.deps.Log.Warn("download session not read", zap.Error(err))
		return false
	}
	return live
}

// charge starts a download session: one download charged against the link's
// capability, then a redirect. Everything that can fail on Paladin's side —
// the presigned URL, the session token — is done before the charge, so a
// charge is never spent on a redirect that was not sent.
func (h *Redeemer) charge(ctx context.Context, w http.ResponseWriter, r *http.Request, l Link, obj PinnedObject) string {
	url, err := h.presign(ctx, l, obj)
	if err != nil {
		return h.failed(w, "presign share link download", err)
	}
	token, hash, err := NewSessionToken()
	if err != nil {
		return h.failed(w, "download session token", err)
	}
	sessionID := uuid.NewV7()
	adm, err := h.svc.caps.Admit(ctx, l.CapabilityID, "share-session:"+sessionID.String())
	switch {
	case errors.Is(err, limes.ErrRequestLimitExceeded):
		h.exhausted(ctx, l)
		return gone(w, OutcomeExhausted)
	case errors.Is(err, limes.ErrExpired):
		return gone(w, OutcomeExpired)
	case errors.Is(err, limes.ErrRevoked):
		return gone(w, OutcomeRevoked)
	case errors.Is(err, limes.ErrBudgetExceeded), errors.Is(err, limes.ErrTenantBudgetExceeded):
		// The link is not spent: it serves again once the budget allows.
		http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
		return OutcomeOverBudget
	case err != nil:
		return h.failed(w, "charge share link download", err)
	}
	now := time.Now().UTC()
	window := h.svc.limits.SessionWindow
	if err := h.svc.store.InsertSession(ctx, Session{
		ID: sessionID, TenantID: l.TenantID, LinkID: l.ID, TokenHash: hash,
		CreatedAt: now, ExpiresAt: now.Add(window),
	}); err != nil {
		// The download is charged and its URL signed: serve it, without a
		// session to resume under.
		h.deps.Log.Warn("download session not recorded", zap.String("share_link_id", l.ID.String()), zap.Error(err))
	} else {
		http.SetCookie(w, &http.Cookie{
			Name: SessionCookie, Value: token, Path: r.URL.Path,
			MaxAge: int(window / time.Second), HttpOnly: true, Secure: true, SameSite: http.SameSiteStrictMode,
		})
	}
	if l.Limited() && adm.Count >= l.MaxDownloads {
		h.exhausted(ctx, l)
	}
	http.Redirect(w, r, url, http.StatusFound)
	return OutcomeServed
}

func (h *Redeemer) exhausted(ctx context.Context, l Link) {
	if _, err := h.svc.store.MarkExhausted(ctx, l.ID, time.Now().UTC(), func(ctx context.Context, tx pgx.Tx) error {
		return h.svc.events.Exhausted(ctx, tx, l)
	}); err != nil {
		h.deps.Log.Warn("share link not marked exhausted", zap.String("share_link_id", l.ID.String()), zap.Error(err))
	}
}

func (h *Redeemer) presign(ctx context.Context, l Link, obj PinnedObject) (string, error) {
	disposition := ContentDisposition(l.Disposition, l.ObjectKey, obj.ContentType)
	return h.deps.Presign.PresignGet(ctx, PresignedGet{
		TenantID: l.TenantID, Collection: l.Collection, ObjectID: l.ObjectID, StorageKey: obj.StorageKey,
		TTL: h.svc.limits.RedirectTTLFor(obj.SizeBytes), Disposition: disposition,
	})
}

func (h *Redeemer) redirect(ctx context.Context, w http.ResponseWriter, l Link, obj PinnedObject, outcome string) string {
	url, err := h.presign(ctx, l, obj)
	if err != nil {
		return h.failed(w, "presign share link download", err)
	}
	w.Header().Set("Location", url)
	w.WriteHeader(http.StatusFound)
	return outcome
}

func (h *Redeemer) failed(w http.ResponseWriter, what string, err error) string {
	h.deps.Log.Error("share link redemption failed", zap.String("step", what), zap.Error(err))
	http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
	return OutcomeFailed
}

func baseName(key string) string {
	if i := strings.LastIndex(key, "/"); i >= 0 {
		return key[i+1:]
	}
	return key
}

func inRanges(addr netip.Addr, ranges []string) bool {
	if !addr.IsValid() {
		return false
	}
	addr = addr.Unmap()
	for _, c := range ranges {
		if p, err := netip.ParsePrefix(c); err == nil && p.Contains(addr) {
			return true
		}
	}
	return false
}
