package userh

import (
	"context"
	"errors"
	"testing"
	"uuid"

	"connectrpc.com/connect/v2"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/apiutil"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	authstore "github.com/oleg-tkachuk/paladin/backend/internal/auth/store"
)

const customRole = "acme.auditor"

func bucketScope(name string) auth.Scope { return auth.Scope{Type: auth.ScopeBucket, Value: name} }

func tenantScope(id uuid.UUID) auth.Scope {
	return auth.Scope{Type: auth.ScopeTenant, Value: id.String()}
}

func scopedCtx(tenant uuid.UUID, scopes ...auth.Scope) context.Context {
	return auth.WithPrincipal(context.Background(), &auth.Principal{
		Subject: "admin", TenantID: tenant, Roles: []string{apiutil.RoleTenantAdmin}, Scopes: scopes,
	})
}

type fakeRevoker struct {
	users []uuid.UUID
	err   error
}

func (f *fakeRevoker) RevokeForUser(_ context.Context, id uuid.UUID) (int64, error) {
	f.users = append(f.users, id)
	return 1, f.err
}

// roleCases say which roles each caller may give, whichever RPC gives them.
var roleCases = []struct {
	name   string
	caller []string
	role   string
	want   connect.Code
}{
	{"tenant admin grants a member", []string{apiutil.RoleTenantAdmin}, apiutil.RoleTenantUser, 0},
	{"tenant admin grants its own role", []string{apiutil.RoleTenantAdmin}, apiutil.RoleTenantAdmin, 0},
	{"tenant admin grants collection admin", []string{apiutil.RoleTenantAdmin}, roleCollectionAdmin, 0},
	{"tenant admin grants platform admin", []string{apiutil.RoleTenantAdmin}, apiutil.RolePlatformAdmin, connect.CodePermissionDenied},
	{"tenant admin grants capability issuer", []string{apiutil.RoleTenantAdmin}, apiutil.RoleCapabilityIssuer, connect.CodePermissionDenied},
	{"tenant admin grants provisioner", []string{apiutil.RoleTenantAdmin}, apiutil.RoleTenantProvisioner, connect.CodePermissionDenied},
	{"tenant admin grants bucket admin", []string{apiutil.RoleTenantAdmin}, apiutil.RoleBucketAdmin, connect.CodePermissionDenied},
	{"tenant admin grants an unknown role", []string{apiutil.RoleTenantAdmin}, customRole, connect.CodePermissionDenied},
	{"a holder grants a custom role", []string{apiutil.RoleTenantAdmin, customRole}, customRole, 0},
	{"a non-admin grants tenant admin", []string{customRole}, apiutil.RoleTenantAdmin, connect.CodePermissionDenied},
	{"a non-admin grants collection admin", []string{customRole}, roleCollectionAdmin, connect.CodePermissionDenied},
	{"platform admin grants anything", []string{apiutil.RolePlatformAdmin}, apiutil.RolePlatformAdmin, 0},
}

func TestRolesGrantedAreWithinTheCallersAuthority(t *testing.T) {
	tenant := uuid.New()
	for _, tc := range roleCases {
		t.Run(tc.name+"/create", func(t *testing.T) {
			repo := &fakeUserRepo{}
			_, err := NewHandler(repo, allowAuthorizer{}).CreateUser(ctxAs(tenant, tc.caller...), CreateUserInput{
				TenantID: tenant, Subject: "u1", InitialPassword: "pw", Roles: []string{tc.role},
			})
			assertGrant(t, err, tc.want, repo.created.Subject != "")
		})
		t.Run(tc.name+"/update", func(t *testing.T) {
			repo := &fakeUserRepo{user: authstore.User{UserID: uuid.New(), TenantID: tenant}}
			_, err := NewHandler(repo, allowAuthorizer{}).UpdateUser(ctxAs(tenant, tc.caller...), UpdateUserInput{
				User: ref(repo.user), UpdateMask: []string{pathRoles}, Roles: []string{tc.role},
			})
			assertGrant(t, err, tc.want, repo.updated.UserID != uuid.Nil())
		})
	}
}

func assertGrant(t *testing.T, err error, want connect.Code, written bool) {
	t.Helper()
	if want == 0 {
		if err != nil || !written {
			t.Fatalf("err = %v, written = %v; want the grant stored", err, written)
		}
		return
	}
	if code(err) != want {
		t.Fatalf("code = %v, want %v", code(err), want)
	}
	if written {
		t.Error("a refused grant was stored")
	}
}

// changes is every RPC that changes an existing user.
func changes(target UserRef) map[string]func(context.Context, *Handler) error {
	scopes := []auth.Scope{bucketScope("b1")}
	return map[string]func(context.Context, *Handler) error{
		"UpdateUser": func(ctx context.Context, h *Handler) error {
			_, err := h.UpdateUser(ctx, UpdateUserInput{User: target, UpdateMask: []string{pathRoles}})
			return err
		},
		"DeleteUser": func(ctx context.Context, h *Handler) error { return h.DeleteUser(ctx, target, 0) },
		"GrantScopes": func(ctx context.Context, h *Handler) error {
			_, err := h.GrantScopes(ctx, target, scopes)
			return err
		},
		"RevokeScopes": func(ctx context.Context, h *Handler) error {
			_, err := h.RevokeScopes(ctx, target, scopes)
			return err
		},
		"ResetPassword": func(ctx context.Context, h *Handler) error {
			_, err := h.ResetPassword(ctx, target, "pw")
			return err
		},
	}
}

// Whoever may reset a user's password can sign in as them, so a tenant admin
// must not manage a more powerful user of its tenant, nor anyone elsewhere.
func TestUserBeyondTheCallersAuthorityIsUntouched(t *testing.T) {
	tenant := uuid.New()
	for name, tc := range map[string]struct {
		ctx  context.Context
		user authstore.User
	}{
		"platform admin of the tenant": {
			ctxAs(tenant, apiutil.RoleTenantAdmin),
			authstore.User{TenantID: tenant, Roles: []string{apiutil.RolePlatformAdmin}},
		},
		"another tenant's user": {
			ctxAs(tenant, apiutil.RoleTenantAdmin),
			authstore.User{TenantID: uuid.New()},
		},
		"unscoped user of a scoped caller": {
			scopedCtx(tenant, tenantScope(tenant)),
			authstore.User{TenantID: tenant},
		},
	} {
		tc.user.UserID = uuid.New()
		for op, change := range changes(ref(tc.user)) {
			t.Run(name+"/"+op, func(t *testing.T) {
				repo, revoker := &fakeUserRepo{user: tc.user}, &fakeRevoker{}
				err := change(tc.ctx, NewHandler(repo, allowAuthorizer{}).WithRefreshRevoker(revoker))
				if code(err) != connect.CodePermissionDenied {
					t.Fatalf("code = %v, want PermissionDenied", code(err))
				}
				if repo.updated.UserID != uuid.Nil() || repo.deletes != 0 || repo.pwdHashSets != 0 || len(revoker.users) != 0 {
					t.Error("the user was changed")
				}
			})
		}
	}
}

func TestScopesGrantedAreWithinTheCallersAuthority(t *testing.T) {
	tenant := uuid.New()
	wildcard := auth.Scope{Type: auth.ScopeWildcard}
	unscoped := ctxAs(tenant, apiutil.RoleTenantAdmin)
	for name, tc := range map[string]struct {
		ctx    context.Context
		scopes []auth.Scope
		want   connect.Code
	}{
		"tenant admin grants a bucket":           {unscoped, []auth.Scope{bucketScope("b1")}, 0},
		"tenant admin grants the wildcard":       {unscoped, []auth.Scope{wildcard}, connect.CodePermissionDenied},
		"platform admin grants the wildcard":     {ctxAs(tenant, apiutil.RolePlatformAdmin), []auth.Scope{wildcard}, 0},
		"bucket-scoped grants its bucket":        {scopedCtx(tenant, bucketScope("b1")), []auth.Scope{bucketScope("b1")}, 0},
		"bucket-scoped grants another bucket":    {scopedCtx(tenant, bucketScope("b1")), []auth.Scope{bucketScope("b2")}, connect.CodePermissionDenied},
		"tenant-scoped grants a bucket":          {scopedCtx(tenant, tenantScope(tenant)), []auth.Scope{bucketScope("b2")}, 0},
		"tenant-scoped grants another tenant":    {scopedCtx(tenant, tenantScope(tenant)), []auth.Scope{tenantScope(uuid.New())}, connect.CodePermissionDenied},
		"scoped caller grants no scope at all":   {scopedCtx(tenant, tenantScope(tenant)), nil, connect.CodePermissionDenied},
		"unscoped caller creates unscoped users": {unscoped, nil, 0},
	} {
		t.Run(name+"/create", func(t *testing.T) {
			repo := &fakeUserRepo{}
			_, err := NewHandler(repo, allowAuthorizer{}).CreateUser(tc.ctx, CreateUserInput{
				TenantID: tenant, Subject: "u1", InitialPassword: "pw", Scopes: tc.scopes,
			})
			assertGrant(t, err, tc.want, repo.created.Subject != "")
		})
		if len(tc.scopes) == 0 {
			continue
		}
		t.Run(name+"/grant", func(t *testing.T) {
			p, _ := auth.PrincipalFromContext(tc.ctx)
			repo := &fakeUserRepo{user: authstore.User{UserID: uuid.New(), TenantID: tenant, Scopes: p.Scopes}}
			_, err := NewHandler(repo, allowAuthorizer{}).GrantScopes(tc.ctx, ref(repo.user), tc.scopes)
			assertGrant(t, err, tc.want, repo.updated.UserID != uuid.Nil())
		})
	}
}

// Removing a user's last scope removes the confinement, which a confined
// caller may not do.
func TestRevokeScopes_ScopedCallerMayNotUnscope(t *testing.T) {
	tenant := uuid.New()
	repo := &fakeUserRepo{user: authstore.User{UserID: uuid.New(), TenantID: tenant, Scopes: []auth.Scope{bucketScope("b1")}}}
	h := NewHandler(repo, allowAuthorizer{})
	_, err := h.RevokeScopes(scopedCtx(tenant, tenantScope(tenant)), ref(repo.user), []auth.Scope{bucketScope("b1")})
	assertGrant(t, err, connect.CodePermissionDenied, repo.updated.UserID != uuid.Nil())
	_, err = h.RevokeScopes(ctxAs(tenant, apiutil.RoleTenantAdmin), ref(repo.user), []auth.Scope{bucketScope("b1")})
	assertGrant(t, err, 0, repo.updated.UserID != uuid.Nil())
}

func TestResetPassword_EndsTheUsersSessions(t *testing.T) {
	tenant := uuid.New()
	user := authstore.User{UserID: uuid.New(), TenantID: tenant, Roles: []string{apiutil.RoleTenantUser}}
	repo, revoker := &fakeUserRepo{user: user}, &fakeRevoker{}
	h := NewHandler(repo, allowAuthorizer{}).WithRefreshRevoker(revoker)
	if _, err := h.ResetPassword(ctxAs(tenant, apiutil.RoleTenantAdmin), ref(user), "pw"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(revoker.users) != 1 || revoker.users[0] != user.UserID {
		t.Errorf("sessions ended for %v, want %v", revoker.users, user.UserID)
	}

	revoker.err = errors.New("store down")
	if _, err := h.ResetPassword(ctxAs(tenant, apiutil.RoleTenantAdmin), ref(user), "pw"); code(err) != connect.CodeInternal {
		t.Errorf("code = %v, want Internal when the sessions stay live", code(err))
	}
}
