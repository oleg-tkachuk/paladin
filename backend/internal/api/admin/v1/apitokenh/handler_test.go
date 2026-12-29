package apitokenh

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"uuid"

	"connectrpc.com/connect/v2"

	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth/api_token"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth/api_token/ratelimit"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
	adminv1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/admin/v1"
)

// ─── Test doubles ────────────────────────────────────────────────────────────

type allowAuthorizer struct{}

func (allowAuthorizer) IsAuthorized(context.Context, *cedar.Principal, cedar.Action, *cedar.Resource, cedar.RequestContext) (cedar.Decision, error) {
	return cedar.DecisionAllow, nil
}

type denyAuthorizer struct{}

func (denyAuthorizer) IsAuthorized(context.Context, *cedar.Principal, cedar.Action, *cedar.Resource, cedar.RequestContext) (cedar.Decision, error) {
	return cedar.DecisionDeny, nil
}

// stubIssuer is the seam the issuer-interface extraction made testable.
type stubIssuer struct {
	req api_token.IssueRequest
	tok *api_token.Token
	err error
}

func (s *stubIssuer) Issue(_ context.Context, r api_token.IssueRequest) (*api_token.Token, error) {
	s.req = r
	if s.err != nil {
		return nil, s.err
	}
	if s.tok != nil {
		return s.tok, nil
	}
	return &api_token.Token{
		ID: uuid.New(), TenantID: r.TenantID, Name: r.Name,
		Plaintext: "paladin_pat_secret123", CreatedBy: r.CreatedBy,
	}, nil
}

type fakeStore struct {
	get         api_token.Token
	getErr      error
	list        []api_token.Token
	listErr     error
	revokeCalls int
}

func (f *fakeStore) Insert(context.Context, api_token.Token, []byte) error { return nil }
func (f *fakeStore) FindByDigest(context.Context, []byte) (api_token.Token, error) {
	return api_token.Token{}, api_token.ErrTokenNotFound
}
func (f *fakeStore) Get(context.Context, uuid.UUID) (api_token.Token, error) {
	return f.get, f.getErr
}
func (f *fakeStore) Revoke(context.Context, uuid.UUID) error { f.revokeCalls++; return nil }
func (f *fakeStore) TouchLastUsed(context.Context, uuid.UUID, uuid.UUID, time.Time) error {
	return nil
}
func (f *fakeStore) ListByTenant(context.Context, api_token.ListByTenantArgs) ([]api_token.Token, string, error) {
	return f.list, "", f.listErr
}
func (f *fakeStore) PurgeExpired(context.Context, time.Duration) (int64, error) { return 0, nil }

type fakeLimiter struct {
	snap ratelimit.Snapshot
	err  error
}

func (fakeLimiter) Allow(context.Context, uuid.UUID, int) (ratelimit.Decision, error) {
	return ratelimit.Decision{Allowed: true}, nil
}
func (f fakeLimiter) Usage(context.Context, uuid.UUID) (ratelimit.Snapshot, error) {
	return f.snap, f.err
}

func ctxAs(roles ...string) context.Context {
	return auth.WithPrincipal(context.Background(), &auth.Principal{
		Subject: "admin", TenantID: uuid.New(), Roles: roles,
	})
}

func code(err error) connect.Code { return connect.CodeOf(err) }

func newHandler(iss tokenIssuer, store api_token.Store, authz cedar.Authorizer) *Handler {
	return NewHandler(iss, store, fakeLimiter{}, authz)
}

// ─── Create ──────────────────────────────────────────────────────────────────

func TestCreate_CedarDenied(t *testing.T) {
	h := newHandler(&stubIssuer{}, &fakeStore{}, denyAuthorizer{})
	_, err := h.Create(ctxAs("platform.admin"), &adminv1.APITokenServiceCreateRequest{
		RateLimit: unlimitedRate(),
		Parent:    "tenants/" + uuid.New().String(), DisplayName: "ci",
	})
	if code(err) != connect.CodePermissionDenied {
		t.Fatalf("code = %v, want PermissionDenied", code(err))
	}
}

func TestCreate_InvalidTenant(t *testing.T) {
	h := newHandler(&stubIssuer{}, &fakeStore{}, allowAuthorizer{})
	_, err := h.Create(ctxAs("platform.admin"), &adminv1.APITokenServiceCreateRequest{
		RateLimit: unlimitedRate(),
		Parent:    "not-a-tenant-name", DisplayName: "ci",
	})
	if code(err) != connect.CodeInvalidArgument {
		t.Fatalf("code = %v, want InvalidArgument", code(err))
	}
}

func TestCreate_SuccessReturnsPlaintextOnce(t *testing.T) {
	tid := uuid.New()
	iss := &stubIssuer{}
	h := newHandler(iss, &fakeStore{}, allowAuthorizer{})
	// Valid resource scopes (tenant:/backend:/bucket:/collection:/*). These must
	// pass the mint-time auth.ParseScope validation and reach the issuer verbatim.
	scopes := []string{"bucket:ci-bucket", "collection:ci-bucket/artifacts"}
	resp, err := h.Create(ctxAs("platform.admin"), &adminv1.APITokenServiceCreateRequest{
		RateLimit: unlimitedRate(),
		Parent:    "tenants/" + tid.String(), DisplayName: "ci-runner", Scopes: scopes,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.GetToken() != "paladin_pat_secret123" {
		t.Errorf("Create should return the one-time plaintext, got %q", resp.GetToken())
	}
	// The LABEL, which is display_name now — `name` on this message is the
	// resource name, as it is everywhere else in the API.
	if resp.GetApiToken().GetDisplayName() != "ci-runner" {
		t.Errorf("display_name = %q, want ci-runner", resp.GetApiToken().GetDisplayName())
	}
	if got := resp.GetApiToken().GetName(); !strings.HasPrefix(got, "tenants/") || !strings.Contains(got, "/apiTokens/") {
		t.Errorf("resource name = %q, want tenants/{t}/apiTokens/{id} — callers address Revoke and GetUsage with it", got)
	}
	// The issuer received the request faithfully, with the caller stamped and
	// the scopes passed through to issuer→store→row unchanged.
	if iss.req.TenantID != tid || iss.req.Name != "ci-runner" || iss.req.CreatedBy != "admin" {
		t.Errorf("issuer got %+v, want tenant=%s name=ci-runner createdBy=admin", iss.req, tid)
	}
	if len(iss.req.Scopes) != len(scopes) {
		t.Fatalf("issuer scopes = %v, want %v", iss.req.Scopes, scopes)
	}
	for i := range scopes {
		if iss.req.Scopes[i] != scopes[i] {
			t.Errorf("issuer scope[%d] = %q, want %q", i, iss.req.Scopes[i], scopes[i])
		}
	}
}

// TestCreate_RejectsMalformedScope proves the mint-path validation: a scope
// string that auth.ParseScope can't decode is rejected at the edge (InvalidArgument)
// and never reaches the issuer — so an operator can't mint a token that would be
// dead-on-arrival (fail-closed) on the data plane.
func TestCreate_RejectsMalformedScope(t *testing.T) {
	iss := &stubIssuer{}
	h := newHandler(iss, &fakeStore{}, allowAuthorizer{})
	_, err := h.Create(ctxAs("platform.admin"), &adminv1.APITokenServiceCreateRequest{
		RateLimit: unlimitedRate(),
		Parent:    "tenants/" + uuid.New().String(), DisplayName: "bad", Scopes: []string{"api:read"}, // legacy vocab — no longer valid
	})
	if code(err) != connect.CodeInvalidArgument {
		t.Fatalf("code = %v, want InvalidArgument", code(err))
	}
	if iss.req.Name != "" {
		t.Error("issuer must NOT be called when a scope is invalid")
	}
}

// TestCreateThenList_ScopesRoundTrip proves scopes survive the row and come back
// on the read path: a token stored WITH scopes surfaces them on List's proto
// mapping (tokenToProto → APIToken.Scopes), the same mapping GetSelf/Get use.
func TestCreateThenList_ScopesRoundTrip(t *testing.T) {
	tid := uuid.New()
	scopes := []string{"tenant:" + tid.String(), "bucket:reports"}
	store := &fakeStore{list: []api_token.Token{
		{ID: uuid.New(), TenantID: tid, Name: "scoped", Scopes: scopes},
	}}
	h := newHandler(&stubIssuer{}, store, allowAuthorizer{})
	resp, err := h.List(ctxAs("platform.admin"), &adminv1.APITokenServiceListRequest{
		Parent: "tenants/" + tid.String(),
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got := resp.GetApiTokens()
	if len(got) != 1 {
		t.Fatalf("got %d tokens, want 1", len(got))
	}
	if gs := got[0].GetScopes(); len(gs) != len(scopes) || gs[0] != scopes[0] || gs[1] != scopes[1] {
		t.Errorf("round-tripped scopes = %v, want %v", gs, scopes)
	}
}

// ─── Revoke ──────────────────────────────────────────────────────────────────

func TestRevoke_InvalidID(t *testing.T) {
	h := newHandler(&stubIssuer{}, &fakeStore{}, allowAuthorizer{})
	_, err := h.Revoke(ctxAs("platform.admin"), &adminv1.APITokenServiceRevokeRequest{Name: "x"})
	if code(err) != connect.CodeInvalidArgument {
		t.Fatalf("code = %v, want InvalidArgument", code(err))
	}
}

func TestRevoke_Success(t *testing.T) {
	store := &fakeStore{}
	h := newHandler(&stubIssuer{}, store, allowAuthorizer{})
	_, err := h.Revoke(ctxAs("platform.admin"), &adminv1.APITokenServiceRevokeRequest{
		Name: "tenants/" + uuid.New().String() + "/apiTokens/" + uuid.New().String(),
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if store.revokeCalls != 1 {
		t.Errorf("Revoke called %d times, want 1", store.revokeCalls)
	}
}

// ─── List ────────────────────────────────────────────────────────────────────

func TestList_InvalidTenant(t *testing.T) {
	h := newHandler(&stubIssuer{}, &fakeStore{}, allowAuthorizer{})
	_, err := h.List(ctxAs("platform.admin"), &adminv1.APITokenServiceListRequest{Parent: "x"})
	if code(err) != connect.CodeInvalidArgument {
		t.Fatalf("code = %v, want InvalidArgument", code(err))
	}
}

func TestList_MapsRows(t *testing.T) {
	store := &fakeStore{list: []api_token.Token{
		{ID: uuid.New(), Name: "a"}, {ID: uuid.New(), Name: "b"},
	}}
	h := newHandler(&stubIssuer{}, store, allowAuthorizer{})
	resp, err := h.List(ctxAs("platform.admin"), &adminv1.APITokenServiceListRequest{
		Parent: "tenants/" + uuid.New().String(),
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(resp.GetApiTokens()) != 2 {
		t.Errorf("got %d tokens, want 2", len(resp.GetApiTokens()))
	}
}

// ─── GetSelf ─────────────────────────────────────────────────────────────────

func TestGetSelf_NotTokenAuth(t *testing.T) {
	h := newHandler(&stubIssuer{}, &fakeStore{}, allowAuthorizer{})
	_, err := h.GetSelf(context.Background(), &adminv1.APITokenServiceGetSelfRequest{})
	if code(err) != connect.CodeNotFound {
		t.Fatalf("code = %v, want NotFound (not token-authenticated)", code(err))
	}
}

func TestGetSelf_ReturnsContextToken(t *testing.T) {
	tok := &api_token.Token{ID: uuid.New(), Name: "self"}
	ctx := auth.WithAPIToken(context.Background(), tok)
	h := newHandler(&stubIssuer{}, &fakeStore{}, allowAuthorizer{})
	resp, err := h.GetSelf(ctx, &adminv1.APITokenServiceGetSelfRequest{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.GetApiToken().GetDisplayName() != "self" {
		t.Errorf("display_name = %q, want the context token", resp.GetApiToken().GetDisplayName())
	}
}

// ─── Get ─────────────────────────────────────────────────────────────────────

// Get answers with the token's metadata under its resource name.
func TestGet_Success(t *testing.T) {
	id, tenantID := uuid.New(), uuid.New()
	store := &fakeStore{get: api_token.Token{ID: id, TenantID: tenantID, Name: "ci-uploader"}}
	h := newHandler(&stubIssuer{}, store, allowAuthorizer{})
	name := "tenants/" + tenantID.String() + "/apiTokens/" + id.String()
	resp, err := h.Get(ctxAs("platform.admin"), &adminv1.APITokenServiceGetRequest{Name: name})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := resp.GetApiToken(); got.GetDisplayName() != "ci-uploader" || got.GetName() != name {
		t.Errorf("token = %q at %q, want ci-uploader at %q", got.GetDisplayName(), got.GetName(), name)
	}
}

func TestGet_Refusals(t *testing.T) {
	foreign := "tenants/" + uuid.New().String() + "/apiTokens/" + uuid.New().String()
	for name, tc := range map[string]struct {
		role, tokenName string
		store           *fakeStore
		want            connect.Code
	}{
		"not found":      {"platform.admin", foreign, &fakeStore{getErr: api_token.ErrTokenNotFound}, connect.CodeNotFound},
		"a bare id":      {"platform.admin", uuid.New().String(), &fakeStore{}, connect.CodeInvalidArgument},
		"another tenant": {"tenant.admin", foreign, &fakeStore{}, connect.CodePermissionDenied},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHandler(&stubIssuer{}, tc.store, allowAuthorizer{})
			_, err := h.Get(ctxAs(tc.role), &adminv1.APITokenServiceGetRequest{Name: tc.tokenName})
			if code(err) != tc.want {
				t.Fatalf("code = %v, want %v", code(err), tc.want)
			}
		})
	}
}

// ─── GetUsage ────────────────────────────────────────────────────────────────

func TestGetUsage_NotFound(t *testing.T) {
	store := &fakeStore{getErr: api_token.ErrTokenNotFound}
	h := newHandler(&stubIssuer{}, store, allowAuthorizer{})
	_, err := h.GetUsage(ctxAs("platform.admin"), &adminv1.APITokenServiceGetUsageRequest{
		Name: "tenants/" + uuid.New().String() + "/apiTokens/" + uuid.New().String(),
	})
	if code(err) != connect.CodeNotFound {
		t.Fatalf("code = %v, want NotFound", code(err))
	}
}

func TestGetUsage_Success(t *testing.T) {
	id, tenantID := uuid.New(), uuid.New()
	store := &fakeStore{get: api_token.Token{ID: id, RateLimitRPM: new(int(60))}}
	h := NewHandler(&stubIssuer{}, store,
		fakeLimiter{snap: ratelimit.Snapshot{CurrentBucketCount: 5, WeightedCount: 7}},
		allowAuthorizer{})
	resp, err := h.GetUsage(ctxAs("platform.admin"), &adminv1.APITokenServiceGetUsageRequest{
		Name: "tenants/" + tenantID.String() + "/apiTokens/" + id.String(),
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if resp.GetLimitRpm() != 60 || resp.GetWeightedCount() != 7 {
		t.Errorf("usage = limit %v weighted %v, want 60 / 7",
			resp.GetLimitRpm(), resp.GetWeightedCount())
	}
}

// A list answers with the counters of the tokens still live, only when asked,
// and lists the tokens all the same when the counters cannot be read.
func TestList_IncludesUsage(t *testing.T) {
	live, gone := time.Now().Add(time.Hour), time.Now().Add(-time.Hour)
	tenantID := uuid.New()
	liveToken := api_token.Token{ID: uuid.New(), TenantID: tenantID, ExpiresAt: live}
	store := &fakeStore{list: []api_token.Token{
		liveToken,
		{ID: uuid.New(), TenantID: tenantID, ExpiresAt: gone},
		{ID: uuid.New(), TenantID: tenantID, ExpiresAt: live, RevokedAt: &gone},
	}}
	for _, tc := range []struct {
		name    string
		include bool
		limiter fakeLimiter
		want    int
	}{
		{"not asked", false, fakeLimiter{}, 0},
		{"asked", true, fakeLimiter{snap: ratelimit.Snapshot{WeightedCount: 7}}, 1},
		{"counters unreadable", true, fakeLimiter{err: errors.New("down")}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := NewHandler(&stubIssuer{}, store, tc.limiter, allowAuthorizer{}).
				List(ctxAs("platform.admin"), &adminv1.APITokenServiceListRequest{
					Parent: "tenants/" + tenantID.String(), IncludeUsage: tc.include,
				})
			if err != nil || len(resp.GetApiTokens()) != len(store.list) {
				t.Fatalf("List = %v, %v; want every token", resp, err)
			}
			if len(resp.GetUsage()) != tc.want {
				t.Fatalf("usage = %v, want %d entries", resp.GetUsage(), tc.want)
			}
			if tc.want == 1 && (resp.GetUsage()[0].GetName() != resp.GetApiTokens()[0].GetName() || resp.GetUsage()[0].GetWeightedCount() != 7) {
				t.Errorf("usage = %v, want the live token's", resp.GetUsage()[0])
			}
		})
	}
}

// Compile-time interface assertions — including the new issuer seam.
var (
	_ tokenIssuer       = (*stubIssuer)(nil)
	_ api_token.Store   = (*fakeStore)(nil)
	_ ratelimit.Limiter = fakeLimiter{}
	_ cedar.Authorizer  = allowAuthorizer{}
)

// ─── cross-tenant minting ────────────────────────────────────────────────────

// ctxAsTenant pins the caller's tenant so the cross-tenant branch can be
// exercised in both directions.
func ctxAsTenant(tenant uuid.UUID, roles ...string) context.Context {
	return auth.WithPrincipal(context.Background(), &auth.Principal{
		Subject: "admin", TenantID: tenant, Roles: roles,
	})
}

// Provisioning a new tenant's first service credential is the reason this RPC
// takes a tenant_id at all. RLS used to refuse the write; now the handler
// authorises it and the store scopes it.
func TestCreate_PlatformAdminMintsForAnotherTenant(t *testing.T) {
	caller, target := uuid.New(), uuid.New()
	iss := &stubIssuer{}
	h := newHandler(iss, &fakeStore{}, allowAuthorizer{})

	_, err := h.Create(ctxAsTenant(caller, "platform.admin"), &adminv1.APITokenServiceCreateRequest{
		RateLimit: unlimitedRate(),
		Parent:    "tenants/" + target.String(), DisplayName: "acme-service", Audience: []string{"data"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if iss.req.TenantID != target {
		t.Errorf("issued for tenant %v, want the requested %v", iss.req.TenantID, target)
	}
}

// ...and everyone else stays inside their own tenant, because the database is
// no longer the thing stopping them.
func TestCreate_NonPlatformAdminCannotMintForAnotherTenant(t *testing.T) {
	caller, target := uuid.New(), uuid.New()
	iss := &stubIssuer{}
	h := newHandler(iss, &fakeStore{}, allowAuthorizer{})

	_, err := h.Create(ctxAsTenant(caller, "tenant.admin"), &adminv1.APITokenServiceCreateRequest{
		RateLimit: unlimitedRate(),
		Parent:    "tenants/" + target.String(), DisplayName: "sneaky", Audience: []string{"data"},
	})

	if code(err) != connect.CodePermissionDenied {
		t.Fatalf("code = %v, want PermissionDenied", code(err))
	}
	if iss.req.Name != "" {
		t.Errorf("issuer was reached with %+v; the mint must not happen at all", iss.req)
	}
}

// A tenant-level admin minting for their OWN tenant is ordinary and must keep
// working — the new check must not turn every non-platform caller away.
func TestCreate_NonPlatformAdminMintsForOwnTenant(t *testing.T) {
	own := uuid.New()
	h := newHandler(&stubIssuer{}, &fakeStore{}, allowAuthorizer{})

	_, err := h.Create(ctxAsTenant(own, "tenant.admin"), &adminv1.APITokenServiceCreateRequest{
		RateLimit: unlimitedRate(),
		Parent:    "tenants/" + own.String(), DisplayName: "own", Audience: []string{"data"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

// ─── roles on tokens ───────────────────────────────────────────────────────

// A token that could grant itself a role would make every other gate
// decorative — mint one with platform.admin and the tenant checks stop meaning
// anything. Granting is therefore platform-only, stricter than minting.
func TestCreate_GrantingRolesRequiresPlatformAdmin(t *testing.T) {
	own := uuid.New()
	iss := &stubIssuer{}
	h := newHandler(iss, &fakeStore{}, allowAuthorizer{})

	_, err := h.Create(ctxAsTenant(own, "tenant.admin"), &adminv1.APITokenServiceCreateRequest{
		RateLimit: unlimitedRate(),
		Parent:    "tenants/" + own.String(), DisplayName: "self-promotion", Audience: []string{"data"},
		Roles: []string{"platform.admin"},
	})

	if code(err) != connect.CodePermissionDenied {
		t.Fatalf("code = %v, want PermissionDenied", code(err))
	}
	if iss.req.Name != "" {
		t.Errorf("issuer was reached with %+v; the mint must not happen", iss.req)
	}
}

// A platform admin grants the narrow role, which is how a consumer gets one.
func TestCreate_PlatformAdminMayGrantTheNarrowRole(t *testing.T) {
	iss := &stubIssuer{}
	h := newHandler(iss, &fakeStore{}, allowAuthorizer{})

	_, err := h.Create(ctxAs("platform.admin"), &adminv1.APITokenServiceCreateRequest{
		RateLimit: unlimitedRate(),
		Parent:    "tenants/" + uuid.New().String(), DisplayName: "acme-issuer", Audience: []string{"admin"},
		Roles: []string{"platform.capability-issuer"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(iss.req.Roles) != 1 || iss.req.Roles[0] != "platform.capability-issuer" {
		t.Errorf("roles reached the issuer as %v", iss.req.Roles)
	}
}

// A roleless mint by a tenant-level caller is unaffected.
func TestCreate_NoRolesNeedsNoPlatformAdmin(t *testing.T) {
	own := uuid.New()
	h := newHandler(&stubIssuer{}, &fakeStore{}, allowAuthorizer{})

	_, err := h.Create(ctxAsTenant(own, "tenant.admin"), &adminv1.APITokenServiceCreateRequest{
		RateLimit: unlimitedRate(),
		Parent:    "tenants/" + own.String(), DisplayName: "ordinary", Audience: []string{"data"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

// The admin plane admits an API token only when it carries roles, so a
// roleless token naming that plane was minted dead: it could not even read
// itself there. Found on the live cluster.
func TestCreate_RefusesARolelessTokenForTheAdminPlane(t *testing.T) {
	own := uuid.New()
	cases := map[string]struct {
		audience []string
		roles    []string
		refused  bool
	}{
		"admin alone":        {audience: []string{auth.TokenPlaneAdmin}, refused: true},
		"admin among others": {audience: []string{auth.TokenPlaneData, auth.TokenPlaneAdmin}, refused: true},
		"admin with a role":  {audience: []string{auth.TokenPlaneAdmin}, roles: []string{"platform.capability-issuer"}},
		"data alone":         {audience: []string{auth.TokenPlaneData}},
		"iam alone":          {audience: []string{auth.TokenPlaneIAM}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			iss := &stubIssuer{}
			h := newHandler(iss, &fakeStore{}, allowAuthorizer{})
			_, err := h.Create(ctxAsTenant(own, "platform.admin"), &adminv1.APITokenServiceCreateRequest{
				RateLimit: unlimitedRate(),
				Parent:    "tenants/" + own.String(), DisplayName: "t", Audience: tc.audience, Roles: tc.roles,
			})
			if !tc.refused {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if connect.CodeOf(err) != connect.CodeInvalidArgument {
				t.Fatalf("err = %v, want InvalidArgument", err)
			}
			if iss.req.Name != "" {
				t.Errorf("issuer was reached with %+v; the mint must not happen", iss.req)
			}
		})
	}
}

// unlimitedRate is a Create request's explicit "no cap".
func unlimitedRate() *adminv1.APITokenServiceCreateRequest_UnlimitedRate {
	return &adminv1.APITokenServiceCreateRequest_UnlimitedRate{UnlimitedRate: true}
}

// Create takes the cap it is given — 0 included, which admits no request —
// or no cap when asked for none, and refuses a request that names neither.
func TestRateLimitOf(t *testing.T) {
	limit := func(n int32) *adminv1.APITokenServiceCreateRequest {
		return &adminv1.APITokenServiceCreateRequest{RateLimit: &adminv1.APITokenServiceCreateRequest_RateLimitRpm{RateLimitRpm: n}}
	}
	for name, tc := range map[string]struct {
		req  *adminv1.APITokenServiceCreateRequest
		want *int
	}{
		"a cap":     {limit(60), new(60)},
		"zero":      {limit(0), new(0)},
		"unlimited": {&adminv1.APITokenServiceCreateRequest{RateLimit: unlimitedRate()}, nil},
	} {
		got, err := rateLimitOf(tc.req)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
			t.Errorf("%s: rateLimitOf = %v, want %v", name, got, tc.want)
		}
	}
	if _, err := rateLimitOf(&adminv1.APITokenServiceCreateRequest{}); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("neither arm: err = %v, want InvalidArgument", err)
	}
}

// A token reads back with its cap on its own arm: no cap is unlimited_rate,
// never a 0 that would read as "admits nothing".
func TestTokenToProtoRateLimit(t *testing.T) {
	open := tokenToProto(api_token.Token{})
	if !open.GetUnlimitedRate() {
		t.Errorf("no cap: rate_limit = %v, want unlimited_rate", open.GetRateLimit())
	}
	frozen := tokenToProto(api_token.Token{RateLimitRPM: new(0)})
	if _, ok := frozen.GetRateLimit().(*adminv1.APIToken_RateLimitRpm); !ok || frozen.GetRateLimitRpm() != 0 {
		t.Errorf("cap 0: rate_limit = %v, want rate_limit_rpm 0", frozen.GetRateLimit())
	}
}
