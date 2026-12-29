// Package authh implements the IAM AuthService — login, refresh, who-am-I,
// password change. The handler is plane-agnostic Go (no Connect imports);
// connectshim/iam wraps it for the wire layer.
package authh

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"uuid"

	"connectrpc.com/connect/v2"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/apiutil"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth/issuer"
	authstore "github.com/oleg-tkachuk/paladin/backend/internal/auth/store"
	"github.com/oleg-tkachuk/paladin/backend/internal/logger"
	"github.com/oleg-tkachuk/paladin/backend/internal/metrics"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
	"github.com/oleg-tkachuk/paladin/backend/internal/rpcerr"
	commonv1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/common/v1"
)

// reuseAuditor records refresh-token reuse to the audit log (admin console).
// Satisfied by admindomain.AuditRepository; optional.
type reuseAuditor interface {
	Insert(ctx context.Context, e admindomain.AuditEntry) error
}

// RefreshTokenDecoder verifies a refresh-token signature and extracts the
// jti / user_id / tenant_id claims. Implemented by the auth package using
// the IAM-audience JWT verifier; we inject it as an interface so the
// handler doesn't depend on JWT internals.
type RefreshTokenDecoder interface {
	DecodeRefresh(token string) (jti, userID, tenantID uuid.UUID, err error)
}

// Handler exposes login + token lifecycle. PolicyEngine is consulted on
// audience escalation (RefreshToken with requested_audience=paladin-admin).
// TenantSlugLookup resolves a tenant UUID to its kebab-case slug. Optional
// at construction — when nil, minted access tokens omit the `tenant_slug`
// claim and Cedar policies fall back to UUID-keyed Tenant UIDs.
type TenantSlugLookup func(ctx context.Context, tenantID uuid.UUID) (string, error)

// tokenMinter is the slice of *issuer.Issuer this handler needs — minting the
// access + refresh JWT pair. Declared as an interface so the handler is
// unit-testable with a stub; the concrete *issuer.Issuer satisfies it
// implicitly, so call sites are unchanged.
type tokenMinter interface {
	MintAccess(c issuer.AccessClaims) (string, time.Time, error)
	MintRefresh(c issuer.RefreshClaims) (string, time.Time, error)
}

// CollectionRoute is one addressable Collection in all three ADR-0014 name
// shapes (A canonical, C tenant-path, B bare alias) plus its (backend,
// bucket) binding. WhoAmI returns these so clients normalize to canonical
// before sending rather than constructing it themselves (Phase 4).
type CollectionRoute struct {
	Canonical  string // A
	TenantPath string // C
	BareAlias  string // B — empty unless this OK sits in the default binding
	Backend    string
	Bucket     string
}

// CollectionRouteLister returns the caller's Collection route table for a
// tenant — the Collections the caller can read, in all three name shapes.
// Optional dependency (WithCollectionRoutes); when unset WhoAmI returns no
// routes. Lives behind an interface so the plane-agnostic auth handler stays
// free of admin-plane (collection / tenant-binding) imports; the concrete
// implementation is wired in the composition root.
type CollectionRouteLister interface {
	// Returns one page of the route table (starting after pageToken; empty =
	// first page) plus nextPageToken — non-empty when more readable Collections
	// remain, so the caller pages until it comes back empty (ADR-0014 Phase 4).
	ListCollectionRoutes(ctx context.Context, tenantID uuid.UUID, pageToken string) (routes []CollectionRoute, nextPageToken string, err error)
}

type Handler struct {
	users          authstore.UserRepository
	refresh        authstore.RefreshTokenRepository
	issuer         tokenMinter
	refreshDecoder RefreshTokenDecoder
	policy         cedar.Authorizer
	tenantSlug     TenantSlugLookup
	now            func() time.Time

	// Optional: WhoAmI Collection route table (ADR-0014 Phase 4). nil → no
	// routes in the response.
	routes CollectionRouteLister

	// Optional: refresh-token reuse-detection observability.
	audit reuseAuditor
	log   *zap.Logger
}

// WithCollectionRoutes installs the source of the WhoAmI Collection route table
// (ADR-0014 Phase 4). Builder-style + optional so existing wire-up and tests
// keep working; unset means WhoAmI returns identity with no routes.
func (h *Handler) WithCollectionRoutes(l CollectionRouteLister) *Handler {
	h.routes = l
	return h
}

// WithReuseAudit wires the audit log + logger used to surface refresh-token
// reuse events. Optional; both nil → revoke-only (no audit row / log).
func (h *Handler) WithReuseAudit(a reuseAuditor, l *zap.Logger) *Handler {
	h.audit = a
	h.log = l
	return h
}

func NewHandler(
	users authstore.UserRepository,
	refresh authstore.RefreshTokenRepository,
	iss tokenMinter,
	dec RefreshTokenDecoder,
	policy cedar.Authorizer,
) *Handler {
	return &Handler{
		users:          users,
		refresh:        refresh,
		issuer:         iss,
		refreshDecoder: dec,
		policy:         policy,
		now:            time.Now,
	}
}

// WithTenantSlugLookup installs the resolver used to populate the
// `tenant_slug` access-token claim. Builder-style so existing wire-up
// callers keep working without breakage.
func (h *Handler) WithTenantSlugLookup(f TenantSlugLookup) *Handler {
	h.tenantSlug = f
	return h
}

// ─── Login ──────────────────────────────────────────────────────────────────

type LoginInput struct {
	Subject  string
	Password string
	// UpstreamCode is an upstream IdP's authorization code. Paladin signs in
	// with its own IAM alone, so a non-empty one is refused.
	UpstreamCode      string
	RequestedAudience string // empty → AudienceData
	// TenantHint optionally narrows the lookup to one tenant. Empty means
	// "lookup across all tenants by subject" — server picks the only match
	// or returns InvalidArgument when ambiguous.
	TenantHint uuid.UUID
}

type LoginOutput struct {
	User             authstore.User
	AccessToken      string
	RefreshToken     string
	AccessExpiresAt  time.Time
	RefreshExpiresAt time.Time
	// Audience actually minted into AccessToken — the resolved value, not
	// what was asked for. RequestedAudience defaults when empty, so the two
	// differ routinely and the caller has no other way to tell.
	Audience string
}

func (h *Handler) Login(ctx context.Context, in LoginInput) (*LoginOutput, error) {
	if in.UpstreamCode != "" {
		metrics.RecordLoginAttempt(ctx, "invalid_argument")
		return nil, connect.NewError(connect.CodeInvalidArgument, "upstream_code is not supported: Paladin signs in with its own IAM")
	}
	if in.Subject == "" {
		metrics.RecordLoginAttempt(ctx, "invalid_argument")
		return nil, connect.NewError(connect.CodeInvalidArgument, "subject required")
	}
	if in.Password == "" {
		metrics.RecordLoginAttempt(ctx, "invalid_argument")
		return nil, connect.NewError(connect.CodeInvalidArgument, "password required")
	}

	u, err := h.resolveLoginUser(ctx, in)
	if err != nil {
		// The outcome is derived from the Connect code rather than passed down
		// from resolveLoginUser, because that function deliberately returns ONE
		// generic "invalid credentials" for several distinct failures so as not
		// to leak whether a subject exists. Reading the code back keeps the
		// metric on the same side of that line: it can say how many logins
		// failed, and cannot say which subjects.
		metrics.RecordLoginAttempt(ctx, loginOutcome(err))
		return nil, err
	}

	audience := in.RequestedAudience
	if audience == "" {
		audience = auth.AudienceData
	}
	if err := h.assertAudienceAllowed(u, audience); err != nil {
		metrics.RecordLoginAttempt(ctx, "audience_denied")
		return nil, err
	}

	access, refresh, accessExp, refreshExp, err := h.mintPair(ctx, u, audience, uuid.Nil(), uuid.Nil())
	if err != nil {
		metrics.RecordLoginAttempt(ctx, "error")
		return nil, internalErr(ctx, "login", err)
	}
	metrics.RecordLoginAttempt(ctx, "ok")

	// The one write on `users` that had no tenant on the context: login runs
	// before a session exists. But by this line the credential has been
	// verified and `u` IS the user, so the tenant is known — pinning it here
	// costs nothing and removes the last pre-session write from the table.
	// What login still needs from a policy is a pre-auth READ, to find this
	// row in the first place; the write no longer needs an exemption.
	if err := h.users.TouchLogin(auth.WithActingTenant(ctx, u.TenantID), u.UserID, h.now()); err != nil {
		// Non-fatal — login succeeded and must not be undone by a bookkeeping
		// write. But last_login_at is what an audit answers "when did this
		// account last sign in" with, so it failing silently turns a
		// compliance field into a lie nobody can date.
		logger.FromContext(ctx).Warn("last_login_at not stamped on login",
			zap.String("user_id", u.UserID.String()), zap.Error(err))
	}

	return &LoginOutput{
		User:             u,
		AccessToken:      access,
		RefreshToken:     refresh,
		AccessExpiresAt:  accessExp,
		RefreshExpiresAt: refreshExp,
		Audience:         audience,
	}, nil
}

// ─── RefreshToken (token-exchange / RFC 8693) ───────────────────────────────

type RefreshInput struct {
	RefreshToken      string
	RequestedAudience string // empty → keep audience of the access token paired with this refresh; v2 requires explicit
}

type RefreshOutput struct {
	AccessToken      string
	RefreshToken     string
	AccessExpiresAt  time.Time
	RefreshExpiresAt time.Time
	// Audience actually minted into AccessToken. See LoginOutput.Audience.
	Audience string
}

// errNotAConsoleToken refuses a refresh token the OAuth Authorization Server
// issued. Its grant names one client, one audience and the scopes a user
// consented to; redeemed here it would mint any audience the user may hold
// (ADR-0035).
var errNotAConsoleToken = connect.NewError(connect.CodeUnauthenticated, "refresh token was issued to an OAuth client")

func issuedToOAuthClient(t authstore.RefreshToken) bool { return t.OAuth != nil }

func (h *Handler) RefreshToken(ctx context.Context, in RefreshInput) (*RefreshOutput, error) {
	if in.RefreshToken == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, "refresh_token required")
	}
	jti, userID, tenantID, err := h.parseRefresh(in.RefreshToken)
	if err != nil {
		return nil, auth.RefreshRefusal(err)
	}

	stored, err := h.refresh.Get(ctx, jti)
	if errors.Is(err, authstore.ErrTokenRevoked) {
		return h.refreshRevoked(ctx, jti, userID, tenantID, in.RequestedAudience)
	}
	if err != nil {
		return nil, refreshLookupFailed(ctx, "refresh token", err)
	}
	if err := h.usable(stored); err != nil {
		return nil, err
	}
	// Presenting a token is what makes it no longer a lost successor its
	// parent's holder may collect — see recoverLostRotation.
	if err := h.refresh.MarkUsed(auth.WithActingTenant(ctx, stored.TenantID), jti); err != nil {
		return nil, internalErr(ctx, "refresh token", err)
	}

	u, audience, err := h.eligibleFor(ctx, userID, tenantID, in.RequestedAudience)
	if err != nil {
		return nil, err
	}

	// Rotation: SUPERSEDE the presented refresh — revoked, and marked as traded
	// in by its own holder rather than killed for cause — then mint a fresh
	// pair in the SAME family so the chain stays linked for reuse-detection.
	//
	// The distinction is what ExchangeAudience reads below. A bare Revoke here
	// would make this token indistinguishable from one revoked by logout or by
	// reuse detection, and the tolerance window could not exist.
	if err := h.refresh.Supersede(auth.WithActingTenant(ctx, stored.TenantID), jti); err != nil {
		// Lost the race: a sibling superseded this token between our read and
		// our write. The database decided it, so the decision holds across
		// every replica and nothing had to be shared to reach it.
		if errors.Is(err, authstore.ErrAlreadyRotated) {
			h.onRefreshRaceLost(ctx, jti, userID)
			return nil, errRotatedBySibling
		}
		return nil, internalErr(ctx, "refresh token", err)
	}
	access, newRefresh, accessExp, refreshExp, err := h.mintPair(ctx, u, audience, stored.FamilyID, jti)
	if err != nil {
		return nil, internalErr(ctx, "refresh token", err)
	}
	return &RefreshOutput{
		AccessToken:      access,
		RefreshToken:     newRefresh,
		AccessExpiresAt:  accessExp,
		RefreshExpiresAt: refreshExp,
		Audience:         audience,
	}, nil
}

// ─── ExchangeAudience ───────────────────────────────────────────────────────
//
// Derives a short-lived access token for a different audience from a
// still-valid refresh token, WITHOUT rotating the refresh chain. This is
// what a multi-plane SPA wants: one login, one refresh-token cookie, but
// simultaneous access tokens for paladin-data, paladin-admin and paladin-iam.
//
// The contract differs from RefreshToken in two ways:
//
//   1. The presented refresh token is validated (signature, store
//      presence, expiry) but is NOT revoked. Subsequent ExchangeAudience
//      calls re-use it.
//   2. No refresh token is returned — the caller already has one.
//
// Same audience-escalation policy as Login/RefreshToken: a user with only
// `tenant.user` cannot exchange into paladin-admin.

type ExchangeAudienceInput struct {
	RefreshToken   string
	TargetAudience string
}

type ExchangeAudienceOutput struct {
	AccessToken     string
	AccessExpiresAt time.Time
}

func (h *Handler) ExchangeAudience(ctx context.Context, in ExchangeAudienceInput) (*ExchangeAudienceOutput, error) {
	if in.RefreshToken == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, "refresh_token required")
	}
	if in.TargetAudience == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, "target_audience required")
	}

	jti, userID, tenantID, err := h.parseRefresh(in.RefreshToken)
	if err != nil {
		return nil, auth.RefreshRefusal(err)
	}
	stored, err := h.refresh.Get(ctx, jti)
	if errors.Is(err, authstore.ErrTokenRevoked) {
		stored, err = h.exchangeRevoked(ctx, jti, userID, tenantID)
	}
	if err != nil {
		return nil, refreshLookupFailed(ctx, "exchange audience", err)
	}
	if err := h.usable(stored); err != nil {
		return nil, err
	}
	if !stored.Revoked {
		if err := h.refresh.MarkUsed(auth.WithActingTenant(ctx, stored.TenantID), jti); err != nil {
			return nil, internalErr(ctx, "exchange audience", err)
		}
	}

	// TargetAudience is required above, so eligibleFor never defaults it.
	u, audience, err := h.eligibleFor(ctx, userID, tenantID, in.TargetAudience)
	if err != nil {
		return nil, err
	}

	// Mint access only — refresh chain stays intact.
	access, accessExp, err := h.mintAccess(ctx, u, audience)
	if err != nil {
		return nil, internalErr(ctx, "exchange audience", err)
	}
	return &ExchangeAudienceOutput{
		AccessToken:     access,
		AccessExpiresAt: accessExp,
	}, nil
}

// exchangeRevoked decides a revoked token presented to ExchangeAudience: it
// is honoured only when its holder is racing its own rotation, and refused —
// as a replay — otherwise.
func (h *Handler) exchangeRevoked(ctx context.Context, jti, userID, tenantID uuid.UUID) (authstore.RefreshToken, error) {
	// Superseded a moment ago means the caller is racing its OWN
	// rotation, not replaying a stolen token: a browser cannot update
	// its cookie between two requests already in flight, so the token
	// it sends here is the one its sibling request just traded in.
	//
	// This RPC consumes nothing — it mints an access token and leaves
	// the chain untouched — so honouring it inside a narrow window
	// costs no rotation guarantee. What it buys is that the console's
	// BFF no longer has to remember rotations in process memory to
	// paper over the race, which is the single reason that process
	// cannot run in more than one replica.
	//
	// Only supersession qualifies. A token revoked for cause — logout,
	// or reuse detection killing the family — has superseded_at NULL
	// and is refused here exactly as before.
	//
	// A token whose successor was never presented is tolerated for
	// longer, for the same reason RefreshToken recovers it: the holder
	// lost the rotation response. Refusing it here would fail every
	// plane's exchange on the page load that is about to recover it.
	tok, err := h.refresh.GetAny(ctx, jti)
	if err == nil && (h.withinSupersessionGrace(tok) || h.lostRotationRecoverable(ctx, tok)) {
		return tok, nil
	}
	h.onRefreshReplayed(ctx, jti, userID, tenantID)
	return authstore.RefreshToken{}, connect.NewError(connect.CodeUnauthenticated, "refresh token rejected")
}

// refreshRevoked decides a revoked token presented to RefreshToken. Replay of
// a rotated token is an RFC 6819 theft signal: the whole family is revoked
// and recorded before the refusal. UNLESS the token was superseded moments
// ago, which is not theft but a sibling that rotated first (see
// errRotatedBySibling), or its successor was never presented, which is a
// holder that lost the rotation response: it gets the successor back.
func (h *Handler) refreshRevoked(ctx context.Context, jti, userID, tenantID uuid.UUID, audience string) (*RefreshOutput, error) {
	tok, err := h.refresh.GetAny(ctx, jti)
	if err == nil {
		if issuedToOAuthClient(tok) {
			return nil, errNotAConsoleToken
		}
		if h.withinSupersessionGrace(tok) {
			h.onRefreshRaceLost(ctx, jti, userID)
			return nil, errRotatedBySibling
		}
		out, rerr := h.recoverLostRotation(ctx, tok, audience)
		if rerr != nil || out != nil {
			return out, rerr
		}
	}
	h.onRefreshReuse(ctx, jti, userID, tenantID)
	return nil, connect.NewError(connect.CodeUnauthenticated, "refresh token rejected")
}

// refreshLookupFailed answers a refresh token the store could not read: one
// not on record is refused like any rejected token, anything else is the
// store's failure.
func refreshLookupFailed(ctx context.Context, op string, err error) error {
	if errors.Is(err, authstore.ErrNotFound) {
		return connect.NewError(connect.CodeUnauthenticated, "refresh token rejected")
	}
	if _, ok := errors.AsType[*connect.Error](err); ok {
		return err
	}
	return internalErr(ctx, op, err)
}

// usable refuses a stored refresh token the console may not spend: one the
// OAuth server issued to a client, or one past its expiry.
func (h *Handler) usable(t authstore.RefreshToken) error {
	if issuedToOAuthClient(t) {
		return errNotAConsoleToken
	}
	if h.now().After(t.ExpiresAt) {
		return connect.NewError(connect.CodeUnauthenticated, "refresh token expired")
	}
	return nil
}

// ─── Revoke ─────────────────────────────────────────────────────────────────

func (h *Handler) Revoke(ctx context.Context, token string) error {
	if token == "" {
		return connect.NewError(connect.CodeInvalidArgument, "token required")
	}
	jti, _, tokenTenant, err := h.parseRefresh(token)
	if err == nil {
		// Revoke the FAMILY, not the single token. A logout ends the session,
		// and the session is the family: one login starts one, every rotation
		// inherits it. Killing only the presented jti left every other member
		// live — including the predecessor a page load had just rotated away
		// from, which the supersession window then honoured for another thirty
		// seconds. The user had logged out and the session had not ended.
		//
		// This does NOT touch the user's other logins: each has its own family,
		// which is the distinction RevokeFamilyOf was built to preserve.
		if _, err := h.refresh.RevokeFamilyOf(auth.WithActingTenant(ctx, tokenTenant), jti); err != nil {
			// The session did not end; saying it did would leave it live.
			return connect.NewError(connect.CodeInternal, "the session could not be ended").WithCause(err)
		}
		return nil
	}
	// Access tokens are stateless — we can't revoke without a denylist.
	// v2 returns OK regardless to stay idempotent; deny-list is a follow-up.
	return nil
}

// ─── WhoAmI ─────────────────────────────────────────────────────────────────

type WhoAmIOutput struct {
	User     authstore.User
	Audience string
	// Routes is one page of the caller's Collection route table (ADR-0014 Phase
	// 4). Empty when no route source is wired or the caller has no readable
	// Collections.
	Routes []CollectionRoute
	// RoutesTruncated is true when more readable Collections remain beyond this
	// page (equivalent to NextPageToken != ""). Kept for clients that don't page.
	RoutesTruncated bool
	// NextPageToken pages the route table: pass it back in the next WhoAmI to
	// fetch the following page. Empty when this is the last page.
	NextPageToken string
}

func (h *Handler) WhoAmI(ctx context.Context, routePageToken string) (*WhoAmIOutput, error) {
	p, err := auth.PrincipalFromContext(ctx)
	if err != nil {
		return nil, connect.NewError(connect.CodeUnauthenticated, err.Error()).WithCause(err)
	}
	// Subject in JWT is the user_id (UUID) when the token was minted via Login.
	id, parseErr := uuid.Parse(p.Subject)
	if parseErr != nil {
		return nil, connect.Errorf(connect.CodeInternal,
			"malformed principal subject %q", p.Subject)
	}
	u, err := h.users.GetByID(ctx, id)
	if err != nil {
		return nil, callerUserErr(ctx, "who am i", err)
	}
	out := &WhoAmIOutput{User: u, Audience: p.Audience}
	// Route table is best-effort: WhoAmI's primary job is identity, so a
	// route-source failure (incl. a Cedar denial for a caller who can't list
	// Collections) degrades to an empty table rather than failing the call.
	if h.routes != nil && u.TenantID != uuid.Nil() {
		routes, nextToken, rErr := h.routes.ListCollectionRoutes(ctx, u.TenantID, routePageToken)
		if rErr != nil {
			logger.FromContext(ctx).Warn("whoami: object-key route lookup failed; returning identity without routes",
				zap.String("tenant_id", u.TenantID.String()),
				zap.Error(rErr))
		} else {
			out.Routes = routes
			out.NextPageToken = nextToken
			out.RoutesTruncated = nextToken != ""
		}
	}
	return out, nil
}

// ─── Memberships / tenant switch ─────────────────────────────────────────────

// Membership is one tenant the caller's subject belongs to. Under the
// 1:1-per-tenant user model a membership == a `users` row, so roles are
// per-membership (the caller can be platform.admin in one tenant and a plain
// user in another).
//
// Roles and Disabled are filled for the current tenant alone. A subject is
// only a name each tenant's admin gives out, so the other rows may be somebody
// else's until SwitchTenant sees their password.
type Membership struct {
	TenantID   uuid.UUID
	TenantSlug string
	Roles      []string
	Disabled   bool
	Current    bool
}

// ListMyMemberships returns every tenant the caller's subject has a user row
// in. The caller is identified from their access token (Subject = user_id); we
// resolve that row's login subject, then scan all tenants for it.
func (h *Handler) ListMyMemberships(ctx context.Context, in ListMembershipsInput) ([]Membership, string, error) {
	cur, err := h.callerUser(ctx)
	if err != nil {
		return nil, "", err
	}
	afterCreated, afterID, err := decodeMembershipCursor(in.PageToken)
	if err != nil {
		return nil, "", connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
	}
	limit := in.PageSize
	if limit <= 0 {
		limit = membershipDefaultPageSize
	}
	// One extra row to detect a further page without a second query.
	// Memberships are, by definition, the subject's rows in EVERY tenant,
	// read while the session is scoped to the current one. users is
	// RLS-covered as of 014, so the read declares itself cross-tenant.
	matches, err := h.users.ListMembershipsBySubject(
		auth.WithCrossTenantRead(ctx), cur.Subject, afterCreated, afterID, limit+1)
	if err != nil {
		return nil, "", internalErr(ctx, "list my memberships", err)
	}
	var next string
	if len(matches) > int(limit) {
		matches = matches[:limit]
		last := matches[len(matches)-1]
		next = encodeMembershipCursor(last.CreatedAt, last.UserID)
	}
	out := make([]Membership, 0, len(matches))
	for _, m := range matches {
		var slug string
		if h.tenantSlug != nil && m.TenantID != uuid.Nil() {
			slug, _ = h.tenantSlug(ctx, m.TenantID)
		}
		row := Membership{TenantID: m.TenantID, TenantSlug: slug}
		if m.TenantID == cur.TenantID {
			row.Current, row.Roles, row.Disabled = true, m.Roles, m.Disabled
		}
		out = append(out, row)
	}
	return out, next, nil
}

// switchAudience is the audience a tenant switch mints for: the one asked
// for, else the plane the caller is working in, else the data plane.
func switchAudience(requested, current string) string {
	switch {
	case requested != "":
		return requested
	case current != "":
		return current
	}
	return auth.AudienceData
}

type SwitchTenantOutput struct {
	User             authstore.User
	AccessToken      string
	RefreshToken     string
	AccessExpiresAt  time.Time
	RefreshExpiresAt time.Time
	// Audience actually minted into AccessToken. See LoginOutput.Audience.
	Audience string
}

// SwitchTenantInput names the tenant to switch into and proves the caller is
// its user.
type SwitchTenantInput struct {
	TargetTenantID uuid.UUID
	// Password is the target row's, which may differ from the one the caller
	// signed in with.
	Password          string
	RequestedAudience string
}

// SwitchTenant mints a fresh access+refresh pair scoped to the target tenant,
// provided the caller's subject has a non-disabled user row there and the
// caller holds that row's password. The subject alone proves nothing: each
// tenant's admin names its users, so anyone could be given another tenant's
// subject. A new refresh family is started (this is a distinct session), so
// revoking the old tenant's session does not touch the new one.
func (h *Handler) SwitchTenant(ctx context.Context, in SwitchTenantInput) (*SwitchTenantOutput, error) {
	targetTenantID, requestedAudience := in.TargetTenantID, in.RequestedAudience
	if targetTenantID == uuid.Nil() {
		return nil, connect.NewError(connect.CodeInvalidArgument, "target tenant required")
	}
	if in.Password == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, "the target tenant's password is required")
	}
	cur, err := h.callerUser(ctx)
	if err != nil {
		return nil, err
	}
	p, _ := auth.PrincipalFromContext(ctx) // callerUser already validated it

	// Point lookup, not a scan. This used to walk every membership the
	// subject had — which broke when the underlying query was capped at five
	// rows, making the sixth and later tenants unreachable ("not a member" for
	// a membership that plainly existed). Asking about the ONE tenant in
	// question cannot regress that way, and does not depend on the listing
	// staying unbounded.
	//
	// The whole point of a switch is to read a row in a DIFFERENT tenant than
	// the session's. WithActingTenant scopes the connection to the target for
	// this read, which is tighter than a cross-tenant widening: it sees that
	// tenant and no other.
	target, err := h.users.GetBySubject(
		auth.WithActingTenant(ctx, targetTenantID), targetTenantID, cur.Subject)
	if err != nil && !errors.Is(err, authstore.ErrNotFound) {
		return nil, internalErr(ctx, "switch tenant", err)
	}
	// One answer whether the tenant does not exist, the caller has no row there
	// or the password is wrong: a missing row has no hash, and matches nothing.
	// PermissionDenied, not Unauthenticated: the caller's own session is good.
	if err != nil {
		target = authstore.User{}
	}
	if auth.CheckPassword(target.PasswordHash, in.Password) != nil {
		return nil, connect.NewError(connect.CodePermissionDenied,
			"not a member of the target tenant, or the password for it is wrong")
	}
	if target.Disabled {
		return nil, connect.NewError(connect.CodePermissionDenied,
			"user is disabled in the target tenant")
	}

	audience := switchAudience(requestedAudience, p.Audience)
	if err := h.assertAudienceAllowed(target, audience); err != nil {
		return nil, err
	}

	access, refresh, accessExp, refreshExp, err := h.mintPair(ctx, target, audience, uuid.Nil(), uuid.Nil())
	if err != nil {
		return nil, internalErr(ctx, "switch tenant", err)
	}
	// SwitchTenant stamps last_login_at on the row in the TARGET tenant while
	// the session is still scoped to the current one — the same shape as the
	// GetBySubject above it.
	if err := h.users.TouchLogin(auth.WithActingTenant(ctx, target.TenantID), target.UserID, h.now()); err != nil {
		// Non-fatal — the switch succeeded. Same reasoning as the login path.
		logger.FromContext(ctx).Warn("last_login_at not stamped on tenant switch",
			zap.String("user_id", target.UserID.String()), zap.Error(err))
	}
	h.auditTenantSwitch(ctx, cur, target)

	return &SwitchTenantOutput{
		User:             target,
		AccessToken:      access,
		RefreshToken:     refresh,
		AccessExpiresAt:  accessExp,
		RefreshExpiresAt: refreshExp,
		Audience:         audience,
	}, nil
}

// callerUser resolves the authenticated caller's current user row from the
// access-token principal (Subject = user_id).
func (h *Handler) callerUser(ctx context.Context) (authstore.User, error) {
	p, err := auth.PrincipalFromContext(ctx)
	if err != nil {
		return authstore.User{}, connect.NewError(connect.CodeUnauthenticated, err.Error()).WithCause(err)
	}
	id, perr := uuid.Parse(p.Subject)
	if perr != nil {
		return authstore.User{}, connect.Errorf(connect.CodeInternal,
			"malformed principal subject %q", p.Subject)
	}
	u, err := h.users.GetByID(ctx, id)
	if err != nil {
		return authstore.User{}, callerUserErr(ctx, "load caller", err)
	}
	return u, nil
}

// The actions of the audit rows this handler writes itself, outside the
// audit interceptor.
const (
	actionTenantSwitched  = "iam.TenantSwitched"
	actionRefreshReplayed = "iam.RefreshTokenReplayed"
	actionRefreshReuse    = "iam.RefreshTokenReuseDetected"
)

// auditTenantSwitch records a best-effort audit row so operator scope changes
// are observable. Never blocks or fails the switch.
func (h *Handler) auditTenantSwitch(ctx context.Context, from, to authstore.User) {
	if h.audit == nil {
		return
	}
	if err := h.audit.Insert(ctx, admindomain.AuditEntry{
		EntryID:       uuid.NewV7(),
		At:            h.now().UTC(),
		ActorSubject:  to.UserID.String(),
		ActorTenantID: to.TenantID,
		ActorAudience: auth.AudienceIAM,
		Action:        actionTenantSwitched,
		ResourceName:  "tenants/" + to.TenantID.String(),
	}); err != nil {
		logger.FromContext(ctx).Error("audit entry not written",
			zap.String("action", actionTenantSwitched), zap.Error(err))
	}
}

// ─── ChangePassword ─────────────────────────────────────────────────────────

func (h *Handler) ChangePassword(ctx context.Context, oldPw, newPw string) error {
	if newPw == "" {
		return connect.NewError(connect.CodeInvalidArgument, "new password required")
	}
	p, err := auth.PrincipalFromContext(ctx)
	if err != nil {
		return connect.NewError(connect.CodeUnauthenticated, err.Error()).WithCause(err)
	}
	id, err := uuid.Parse(p.Subject)
	if err != nil {
		return internalErr(ctx, "change password", err)
	}
	u, err := h.users.GetByID(ctx, id)
	if err != nil {
		return callerUserErr(ctx, "change password", err)
	}
	if err := auth.CheckPassword(u.PasswordHash, oldPw); err != nil {
		return connect.NewError(connect.CodeUnauthenticated, "invalid old password")
	}
	hash, err := auth.HashPassword(newPw)
	if err != nil {
		return connect.NewError(connect.CodeInvalidArgument, err.Error()).WithCause(err)
	}
	if err := h.users.UpdatePasswordHash(ctx, id, hash); err != nil {
		return internalErr(ctx, "change password", err)
	}
	// Defensive: invalidate all refresh tokens on password change. The new
	// password stands either way; a failure leaves the old sessions live,
	// which an operator must hear about.
	if _, err := h.refresh.RevokeForUser(ctx, id); err != nil {
		logger.FromContext(ctx).Error("sessions not ended after a password change",
			zap.String("user_id", id.String()), zap.Error(err))
	}
	return nil
}

// ─── internals ──────────────────────────────────────────────────────────────

// assertAudienceAllowed prevents privilege escalation: a user without
// admin-tier roles cannot mint a paladin-admin token. The Cedar engine handles
// fine-grained per-resource policy at handler-time; this is just a gate so
// the user can't even get an admin-aud JWT minted.
func (h *Handler) assertAudienceAllowed(u authstore.User, audience string) error {
	switch err := apiutil.AudienceEligible(u.Roles, audience); {
	case err == nil:
		return nil
	case errors.Is(err, apiutil.ErrAudienceRole):
		return connect.NewError(connect.CodePermissionDenied,
			"insufficient role for paladin-admin audience")
	default:
		return connect.Errorf(connect.CodeInvalidArgument,
			"unsupported audience %q", audience)
	}
}

// resolveLoginUser picks the user row a Login authenticates against and
// verifies the password. With a tenant hint the lookup is scoped to that
// tenant. Without one the subject may hold a row in SEVERAL tenants (one
// membership per tenant — the model behind SwitchTenant), so the password is
// checked against every candidate (FindBySubjectGlobal caps at 5 rows, so at
// most 5 bcrypt comparisons) and the session lands in the most recently
// used matching tenant; re-scoping afterwards is what the tenant switcher is
// for. This replaced the earlier "multiple tenants — supply X-Tenant-Id"
// InvalidArgument: the login form sends no hint, so a multi-tenant subject
// could never sign in through the UI at all.
// loginOutcome maps a resolveLoginUser error to a bounded metric label. It
// reads the Connect code rather than the message on purpose: the messages are
// deliberately identical across several failures so nothing leaks whether a
// subject exists, and a metric label must not be the place that distinction
// reappears.
func loginOutcome(err error) string {
	switch connect.CodeOf(err) {
	case connect.CodeUnauthenticated:
		return "invalid_credentials"
	case connect.CodeInvalidArgument:
		return "invalid_argument"
	default:
		return "error"
	}
}

func (h *Handler) resolveLoginUser(ctx context.Context, in LoginInput) (authstore.User, error) {
	if in.TenantHint != uuid.Nil() {
		return h.loginInTenant(ctx, in)
	}
	matches, err := h.users.FindBySubjectGlobal(ctx, in.Subject)
	if err != nil {
		return authstore.User{}, internalErr(ctx, "resolve login user", err)
	}
	switch len(matches) {
	case 0:
		return checkLoginRow(authstore.User{}, in.Password)
	case 1:
		return checkLoginRow(matches[0], in.Password)
	}
	best := bestLoginMatch(matches, in.Password)
	if best == nil {
		return authstore.User{}, connect.NewError(connect.CodeUnauthenticated, "invalid credentials")
	}
	return *best, nil
}

// loginInTenant authenticates against the subject's row in the tenant the
// login names. A subject not there answers as a wrong password does, so the
// endpoint does not say whether it exists.
func (h *Handler) loginInTenant(ctx context.Context, in LoginInput) (authstore.User, error) {
	u, err := h.users.GetBySubject(ctx, in.TenantHint, in.Subject)
	if errors.Is(err, authstore.ErrNotFound) {
		return checkLoginRow(authstore.User{}, in.Password)
	}
	if err != nil {
		return authstore.User{}, internalErr(ctx, "resolve login user", err)
	}
	return checkLoginRow(u, in.Password)
}

// bestLoginMatch is the membership of a multi-tenant subject that login lands
// in: of those the password opens, the most recently used. Disabled and
// federated rows are silently skipped (unlike the single-row path) — with
// several candidates, per-row detail would leak which tenants the subject is
// in. nil when the password opens none.
func bestLoginMatch(matches []authstore.User, password string) *authstore.User {
	var best *authstore.User
	for i := range matches {
		m := &matches[i]
		if m.Disabled || len(m.PasswordHash) == 0 || auth.CheckPassword(m.PasswordHash, password) != nil {
			continue
		}
		if best == nil || usedMoreRecently(*m, *best) {
			best = m
		}
	}
	return best
}

// usedMoreRecently reports whether a was logged into after b; a membership
// never logged into is never the more recent.
func usedMoreRecently(a, b authstore.User) bool {
	return a.LastLoginAt != nil && (b.LastLoginAt == nil || a.LastLoginAt.After(*b.LastLoginAt))
}

// checkLoginRow checks password against u, the zero User when the login named
// nobody. The password comes first and every failure of it answers alike: no
// such user, a user without a password and a wrong password. That the user is
// disabled is said only to whoever holds the password.
func checkLoginRow(u authstore.User, password string) (authstore.User, error) {
	if err := auth.CheckPassword(u.PasswordHash, password); err != nil {
		return authstore.User{}, connect.NewError(connect.CodeUnauthenticated, "invalid credentials")
	}
	if u.Disabled {
		return authstore.User{}, connect.NewError(connect.CodePermissionDenied, "user disabled")
	}
	return u, nil
}

// mintAccess mints a user access token for audience. Tenant slug lookup
// failure is non-fatal: the token still binds the tenant by UUID, and Cedar
// policies fall back to UUID-keyed Tenant UIDs.
func (h *Handler) mintAccess(ctx context.Context, u authstore.User, audience string) (string, time.Time, error) {
	var slug string
	if h.tenantSlug != nil && u.TenantID != uuid.Nil() {
		slug, _ = h.tenantSlug(ctx, u.TenantID)
	}
	access, exp, err := h.issuer.MintAccess(issuer.AccessClaims{
		Subject:    u.UserID.String(),
		TenantID:   u.TenantID,
		TenantSlug: slug,
		Audience:   audience,
		Roles:      u.Roles,
		Scopes:     u.Scopes,
		Kind:       auth.PrincipalKindUser,
	})
	if err != nil {
		return "", time.Time{}, fmt.Errorf("mint access: %w", err)
	}
	return access, exp, nil
}

// eligibleFor loads the token's user, refuses one that is gone, disabled or
// moved tenant, and resolves the requested audience (data when empty) against
// what that user may hold.
func (h *Handler) eligibleFor(ctx context.Context, userID, tenantID uuid.UUID, requested string) (authstore.User, string, error) {
	u, err := h.users.GetByID(ctx, userID)
	if err != nil {
		return authstore.User{}, "", connect.NewError(connect.CodeUnauthenticated, "user no longer exists")
	}
	if u.Disabled || u.TenantID != tenantID {
		return authstore.User{}, "", connect.NewError(connect.CodePermissionDenied, "user no longer eligible")
	}
	audience := requested
	if audience == "" {
		audience = auth.AudienceData
	}
	if err := h.assertAudienceAllowed(u, audience); err != nil {
		return authstore.User{}, "", err
	}
	return u, audience, nil
}

// lostRotationRecoveryWindow bounds how long after a rotation the holder of
// the superseded token may still collect the successor it never received.
//
// The grace window (supersessionGrace) covers two requests racing one
// rotation. This covers the response that never arrived: the client — a
// browser that navigated away while /api/auth/me was in flight — still holds
// the superseded token, and without recovery its next presentation after the
// grace was a replay to reuse detection, which revoked the family.
//
// Any recovery widens what a stolen predecessor is worth, so it is bounded
// twice: by this window, and by the successor never having been presented. A
// thief replaying an old token arrives after the holder moved on, and the
// holder moving on is exactly what marks the successor used; that replay
// still meets reuse detection. Ten minutes outlasts the console's rotation
// schedule (one rotation per five minutes of session age) with room for a
// slow page load.
const lostRotationRecoveryWindow = 10 * time.Minute

// lostRotationRecoverable reports whether parent was superseded by rotation
// within the recovery window and its successor has never been presented.
func (h *Handler) lostRotationRecoverable(ctx context.Context, parent authstore.RefreshToken) bool {
	_, ok, err := h.unusedSuccessorOf(ctx, parent)
	return err == nil && ok
}

func (h *Handler) unusedSuccessorOf(ctx context.Context, parent authstore.RefreshToken) (authstore.RefreshToken, bool, error) {
	// superseded_at is cleared when a family is killed (logout, reuse
	// detection), so a deliberately ended session never qualifies.
	if parent.SupersededAt == nil || h.now().Sub(*parent.SupersededAt) > lostRotationRecoveryWindow {
		return authstore.RefreshToken{}, false, nil
	}
	succ, err := h.refresh.UnusedSuccessor(auth.WithActingTenant(ctx, parent.TenantID), parent.JTI)
	if errors.Is(err, authstore.ErrNotFound) {
		return authstore.RefreshToken{}, false, nil
	}
	if err != nil {
		return authstore.RefreshToken{}, false, err
	}
	if h.now().After(succ.ExpiresAt) {
		return authstore.RefreshToken{}, false, nil
	}
	return succ, true, nil
}

// recoverLostRotation re-issues parent's unused successor to parent's holder:
// the same jti, signed again with the row's own expiry, so the store and
// reuse detection still see one token. It returns nil, nil when parent does
// not qualify, leaving the caller to treat the presentation as a replay.
func (h *Handler) recoverLostRotation(ctx context.Context, parent authstore.RefreshToken, requestedAudience string) (*RefreshOutput, error) {
	succ, ok, err := h.unusedSuccessorOf(ctx, parent)
	if err != nil {
		return nil, internalErr(ctx, "recover lost rotation", err)
	}
	if !ok {
		return nil, nil
	}
	u, audience, err := h.eligibleFor(ctx, succ.UserID, succ.TenantID, requestedAudience)
	if err != nil {
		return nil, err
	}
	access, accessExp, err := h.mintAccess(ctx, u, audience)
	if err != nil {
		return nil, internalErr(ctx, "recover lost rotation", err)
	}
	refresh, refreshExp, err := h.issuer.MintRefresh(issuer.RefreshClaims{
		Subject:   u.UserID.String(),
		TenantID:  u.TenantID,
		UserID:    u.UserID,
		TokenID:   succ.JTI,
		ExpiresAt: succ.ExpiresAt,
	})
	if err != nil {
		return nil, rpcerr.New(connect.CodeInternal, fmt.Errorf("mint refresh: %w", err))
	}
	logger.FromContext(ctx).Info("re-issued a rotation whose response was lost",
		zap.String("user_id", u.UserID.String()),
		zap.String("jti", succ.JTI.String()))
	return &RefreshOutput{
		AccessToken:      access,
		RefreshToken:     refresh,
		AccessExpiresAt:  accessExp,
		RefreshExpiresAt: refreshExp,
		Audience:         audience,
	}, nil
}

// mintPair issues an access+refresh pair. familyID groups the refresh chain:
// pass uuid.Nil for a fresh login (a new family is generated) or the previous
// token's family on rotation so the chain stays linked for reuse-detection.
func (h *Handler) mintPair(ctx context.Context, u authstore.User, audience string, familyID, parentID uuid.UUID) (
	access string, refresh string, accessExp, refreshExp time.Time, err error,
) {
	if familyID == uuid.Nil() {
		familyID = uuid.NewV7()
	}
	// Resolve tenant slug if a lookup is configured. Failure is non-fatal
	// — the access token can still be minted with UUID-only tenant binding,
	// and Cedar policies fall back to UUID-keyed Tenant UIDs. Logging the
	// failure is the caller's responsibility (the minting RPC has access
	// to a logger; this helper does not).
	access, accessExp, err = h.mintAccess(ctx, u, audience)
	if err != nil {
		return "", "", time.Time{}, time.Time{}, err
	}

	tokenID := uuid.NewV7()
	refresh, refreshExp, err = h.issuer.MintRefresh(issuer.RefreshClaims{
		Subject:  u.UserID.String(),
		TenantID: u.TenantID,
		UserID:   u.UserID,
		TokenID:  tokenID,
	})
	if err != nil {
		return "", "", time.Time{}, time.Time{}, fmt.Errorf("mint refresh: %w", err)
	}
	if err := h.refresh.Insert(auth.WithActingTenant(ctx, u.TenantID), authstore.RefreshToken{
		JTI:       tokenID,
		FamilyID:  familyID,
		UserID:    u.UserID,
		TenantID:  u.TenantID,
		IssuedAt:  h.now(),
		ExpiresAt: refreshExp,
		ParentID:  parentID,
	}); err != nil {
		return "", "", time.Time{}, time.Time{}, fmt.Errorf("persist refresh: %w", err)
	}
	return access, refresh, accessExp, refreshExp, nil
}

// parseRefresh delegates to the injected RefreshTokenDecoder.
// onRefreshReplayed records a spent refresh token presented to a
// NON-consuming RPC and leaves the family alone.
//
// ExchangeAudience mints an access token without touching the chain, so a
// token that a concurrent rotation spent a millisecond earlier arrives here
// routinely: the console's BFF fires /me and the audience exchanges together
// carrying one cookie, because the browser cannot update it between requests
// in flight. Treating that as theft revoked the live successor too, and the
// operator was signed out by a race they could not have avoided — observed
// under the e2e suite roughly once per full run.
//
// Declining to revoke costs no containment. The presented token is already
// spent and mints nothing; an attacker holding it gains exactly what the
// legitimate caller gets here, which is a rejection. What reuse detection
// genuinely buys on this path is the SIGNAL, so the audit row stays and says
// plainly that nothing was revoked. Containment stays where the RFC puts it:
// on rotation, which is the call an attacker must make to get a usable token.
func (h *Handler) onRefreshReplayed(ctx context.Context, jti, userID, tenantID uuid.UUID) {
	logger.FromContext(ctx).Warn("spent refresh token presented to a non-consuming RPC; rejected, family left intact",
		zap.String("user_id", userID.String()),
		zap.String("jti", jti.String()))
	if h.audit == nil {
		return
	}
	if err := h.audit.Insert(ctx, admindomain.AuditEntry{
		EntryID:       uuid.NewV7(),
		At:            h.now().UTC(),
		ActorSubject:  userID.String(),
		ActorTenantID: tenantID,
		ActorAudience: auth.AudienceIAM,
		Action:        actionRefreshReplayed,
		ResourceName:  "users/" + userID.String(),
		ErrorMessage:  "spent refresh token presented to ExchangeAudience; rejected without revoking the family",
	}); err != nil {
		logger.FromContext(ctx).Error("audit entry not written",
			zap.String("action", actionRefreshReplayed), zap.Error(err))
	}
}

// supersessionGrace is how long after a rotation the superseded token is still
// honoured by the NON-CONSUMING paths.
//
// Sized to the thing it covers: two requests a browser dispatched together,
// where the second carries the cookie the first is in the middle of replacing.
// That gap is milliseconds; seconds of tolerance is already generous. It is
// deliberately far shorter than the token's lifetime — this is a window for a
// race, not a second validity period.
//
// What it costs: inside the window, a stolen token that was ALREADY rotated
// can still mint an access token. It cannot rotate, cannot extend itself, and
// the window closes on its own. That is the standard replay allowance in
// rotating-refresh-token schemes, and it is the price of not keeping the same
// state in every client that talks to this API.
const supersessionGrace = 30 * time.Second

// errRotatedBySibling is what a caller gets when its refresh token was traded
// in by a concurrent request carrying the same cookie — two tabs opened
// together, each running the console's session bootstrap.
//
// Aborted, not Unauthenticated, and the distinction is the whole point. The
// session is fine; this particular request lost a race and can retry
// differently. A client that reads Unauthenticated here signs the operator
// out of a working session, which is exactly the bug this replaced.
//
// It is deliberately NOT a rotation. The loser does not get a refresh token —
// it gets told to ask ExchangeAudience instead, which mints an access token
// without touching the chain and already tolerates a just-superseded token.
// So a stolen token that lost its race still cannot obtain one, and reuse
// detection on this path stays exactly as strict as it was.
var errRotatedBySibling = rpcerr.WithReason(connect.NewError(connect.CodeAborted,
	"refresh token was rotated by a concurrent request; derive an access token with ExchangeAudience instead"), commonv1.ErrorReason_ERROR_REASON_REFRESH_TOKEN_ROTATED)

// onRefreshRaceLost records a lost rotation race. Info, not Warn: this is an
// expected outcome of two tabs bootstrapping together, and logging it as a
// warning taught operators to ignore the log line that also reports theft.
//
// No audit event and no family revocation — nothing suspicious happened, and
// the family is healthy by construction, since the winner is holding its new
// head.
func (h *Handler) onRefreshRaceLost(ctx context.Context, jti, userID uuid.UUID) {
	logger.FromContext(ctx).Info("refresh token rotated by a concurrent request; caller told to exchange instead",
		zap.String("user_id", userID.String()),
		zap.String("jti", jti.String()))
}

// withinSupersessionGrace reports whether a revoked token was revoked BY
// ROTATION and recently enough to still be honoured.
//
// Both halves are load-bearing, and the first carries more weight than it
// looks. superseded_at is written by rotation and by nothing else — and it is
// CLEARED again when the family is deliberately killed, by logout or by reuse
// detection (see RevokeRefreshTokenFamily). Without that clearing the stamp
// was write-once, so a predecessor stayed "recently superseded" after its
// session had ended and this window kept honouring it for the rest of its
// thirty seconds. Verified on a live stack rather than reasoned about: log in,
// load a page (which rotates), log out, present the pre-rotation token — 200.
//
// Asking the family whether it still had a live member would have been the
// wrong question: rotation supersedes the old token and inserts the new one in
// two statements, so there is an instant where a family legitimately has none,
// and a concurrent sibling would be refused for a race rather than a
// revocation. Tried, and it broke the two-tab case it was meant to protect.
func (h *Handler) withinSupersessionGrace(t authstore.RefreshToken) bool {
	if t.SupersededAt == nil {
		return false
	}
	if h.now().After(t.ExpiresAt) {
		return false
	}
	return h.now().Sub(*t.SupersededAt) <= supersessionGrace
}

// onRefreshReuse revokes the replayed token's FAMILY (RFC 6819 reuse
// detection — not every session the user has; RevokeRefreshTokenFamily is
// scoped to the compromised chain), logs a warning, and writes an audit row
// (is_error → highlighted in the admin audit console). Best-effort — never
// alters the caller's already decided rejection.
//
// Reserved for the CONSUMING path. Rotation is where presenting a spent token
// is evidence rather than coincidence: the legitimate holder can only have one
// live token, so a second presentation means two holders. Reaching for this on
// a read-only path costs real sessions and buys nothing — see
// onRefreshReplayed.
func (h *Handler) onRefreshReuse(ctx context.Context, jti, userID, tenantID uuid.UUID) {
	revoked, err := h.refresh.RevokeFamilyOf(auth.WithActingTenant(ctx, tenantID), jti)
	logger.FromContext(ctx).Warn("refresh token reuse detected; revoked the token family",
		zap.String("user_id", userID.String()),
		zap.Int64("revoked", revoked),
		zap.Error(err))
	if h.audit == nil {
		return
	}
	if err := h.audit.Insert(ctx, admindomain.AuditEntry{
		EntryID:       uuid.NewV7(),
		At:            h.now().UTC(),
		ActorSubject:  userID.String(),
		ActorTenantID: tenantID,
		ActorAudience: auth.AudienceIAM,
		Action:        actionRefreshReuse,
		ResourceName:  "users/" + userID.String(),
		ErrorMessage:  "rotated refresh token replayed; token family revoked",
	}); err != nil {
		logger.FromContext(ctx).Error("audit entry not written",
			zap.String("action", actionRefreshReuse), zap.Error(err))
	}
}

func (h *Handler) parseRefresh(token string) (uuid.UUID, uuid.UUID, uuid.UUID, error) {
	if h.refreshDecoder == nil {
		return uuid.Nil(), uuid.Nil(), uuid.Nil(), errors.New("refresh decoder not configured")
	}
	return h.refreshDecoder.DecodeRefresh(token)
}

// ─── Membership paging ──────────────────────────────────────────────────────

// membershipDefaultPageSize is deliberately larger than the 50 other List RPCs
// default to. This endpoint backs the tenant switcher, and a membership the
// switcher does not show is a tenant the caller cannot reach — truncating it
// hides access rather than trimming a display. The page bounds the
// pathological account; it is not meant to be hit by an ordinary one.
const membershipDefaultPageSize = 500

// ListMembershipsInput carries the page controls for ListMyMemberships.
type ListMembershipsInput struct {
	PageSize  int32
	PageToken string
}

// Membership cursors are "<unix_nanos>:<uuid>" — the (created_at, id) tuple
// the query orders by. Opaque to the caller by contract; readable here because
// a malformed cursor should produce InvalidArgument, not a silent first page.
func encodeMembershipCursor(created time.Time, id uuid.UUID) string {
	return strconv.FormatInt(created.UnixNano(), 10) + ":" + id.String()
}

func decodeMembershipCursor(tok string) (time.Time, uuid.UUID, error) {
	if tok == "" {
		// Zero time sorts before every row; uuid.Nil is the lowest uuid.
		return time.Time{}, uuid.Nil(), nil
	}
	nanos, idStr, ok := strings.Cut(tok, ":")
	if !ok {
		return time.Time{}, uuid.Nil(), fmt.Errorf("malformed page_token %q", tok)
	}
	n, err := strconv.ParseInt(nanos, 10, 64)
	if err != nil {
		return time.Time{}, uuid.Nil(), fmt.Errorf("malformed page_token %q: %w", tok, err)
	}
	id, err := uuid.Parse(idStr)
	if err != nil {
		return time.Time{}, uuid.Nil(), fmt.Errorf("malformed page_token %q: %w", tok, err)
	}
	return time.Unix(0, n).UTC(), id, nil
}

// errCallerUserGone answers a caller whose own user is no longer there.
var errCallerUserGone = errors.New("user not found")

// callerUserErr answers a failure to load the caller's own user: one that is
// gone is NotFound in the product's words, a store that failed is internal.
func callerUserErr(ctx context.Context, op string, err error) error {
	if errors.Is(err, authstore.ErrNotFound) {
		return connect.NewError(connect.CodeNotFound, errCallerUserGone.Error()).WithCause(errors.Join(errCallerUserGone, err))
	}
	return internalErr(ctx, op, err)
}

// internalErr logs why op failed for a reason the caller cannot fix, and
// answers it as internal. Token values never reach it: err is a store's,
// a minter's or a hasher's.
func internalErr(ctx context.Context, op string, err error) error {
	logger.FromContext(ctx).Error("auth operation failed", zap.String("op", op), zap.Error(err))
	return connect.NewError(connect.CodeInternal, err.Error()).WithCause(err)
}
