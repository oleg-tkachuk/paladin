package operationh

import (
	"context"
	"testing"
	"uuid"

	"connectrpc.com/connect/v2"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/apiutil"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
)

// Every tenant's operations are a platform admin's to list, in a cross-tenant
// read; the listing and its counts agree on it. Another caller is refused, and
// the refusal is logged.
func TestListOperationsOfEveryTenant(t *testing.T) {
	own, other := uuid.New(), uuid.New()
	const subject = "admin"
	principal := func(role string) context.Context {
		return auth.WithPrincipal(context.Background(), &auth.Principal{Subject: subject, TenantID: own, Roles: []string{role}})
	}
	admin, member := principal(apiutil.RolePlatformAdmin), principal(apiutil.RoleTenantAdmin)

	cases := []struct {
		name          string
		ctx           context.Context
		in            ListInput
		wantInitiator string
		wantCode      connect.Code
	}{
		{"a platform admin", admin, ListInput{AllTenants: true}, "", 0},
		{"a platform admin, its own in any tenant", admin, ListInput{AllTenants: true, Mine: true}, subject, 0},
		{"a platform admin, naming one tenant too", admin, ListInput{AllTenants: true, TenantID: other}, "", connect.CodeInvalidArgument},
		{"a tenant's member", member, ListInput{AllTenants: true}, "", connect.CodePermissionDenied},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var seen []ListArgs
			crossTenant := true
			see := func(ctx context.Context, args ListArgs) {
				seen = append(seen, args)
				crossTenant = crossTenant && auth.CrossTenantRead(ctx)
			}
			fr := &fakeRepo{
				listFn: func(ctx context.Context, args ListArgs) ([]Operation, string, error) {
					see(ctx, args)
					return nil, "", nil
				},
				countFn: func(ctx context.Context, args ListArgs) ([]FacetCount, error) {
					see(ctx, args)
					return nil, nil
				},
			}
			authz := allowAuthorizer()
			core, logs := observer.New(zap.WarnLevel)
			h := NewHandler(fr, authz)
			h.SetLogger(zap.New(core))
			tc.in.PageSize = 10
			_, _, listErr := h.ListOperations(tc.ctx, tc.in)
			_, countErr := h.CountOperationFacets(tc.ctx, tc.in)
			if tc.wantCode != 0 {
				wantCode(t, listErr, tc.wantCode)
				wantCode(t, countErr, tc.wantCode)
				if len(seen) != 0 || len(authz.calls) != 0 {
					t.Error("a refused call reached the policy or the store")
				}
				if tc.wantCode == connect.CodePermissionDenied && logs.Len() == 0 {
					t.Error("the refusal was not logged")
				}
				return
			}
			if listErr != nil || countErr != nil {
				t.Fatalf("list: %v, count: %v", listErr, countErr)
			}
			if len(seen) != 2 || !crossTenant {
				t.Fatalf("read %d times, across tenants %v; want a listing and a count, both across tenants", len(seen), crossTenant)
			}
			for _, args := range seen {
				if !args.AllTenants || args.Initiator != tc.wantInitiator {
					t.Errorf("read all_tenants=%v initiator=%q, want true and %q", args.AllTenants, args.Initiator, tc.wantInitiator)
				}
			}
			for _, c := range authz.calls {
				if c.resource.TenantID != own {
					t.Errorf("authorized on %v, want the caller's own tenant", c.resource.TenantID)
				}
			}
		})
	}
}

// One tenant's listing never reads across tenants.
func TestListOperationsOfOneTenantStaysInIt(t *testing.T) {
	own, other := uuid.New(), uuid.New()
	admin := auth.WithPrincipal(context.Background(), &auth.Principal{Subject: "admin", TenantID: own, Roles: []string{apiutil.RolePlatformAdmin}})
	for name, in := range map[string]ListInput{"its own": {}, "another": {TenantID: other}} {
		fr := &fakeRepo{listFn: func(ctx context.Context, args ListArgs) ([]Operation, string, error) {
			if auth.CrossTenantRead(ctx) || args.AllTenants {
				t.Errorf("%s: read across tenants", name)
			}
			return nil, "", nil
		}}
		if _, _, err := NewHandler(fr, allowAuthorizer()).ListOperations(admin, in); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
}
