package operationh

import (
	"context"
	"testing"
	"uuid"

	"connectrpc.com/connect/v2"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/apiutil"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
)

// A batch a platform admin runs on another tenant's collection is that
// tenant's operation. Its submitter could neither read nor cancel it: Get and
// Cancel read the caller's own tenant. A name qualified by the tenant admits
// the admin to it (ActOnTenant), and both read that tenant, in the policy, the
// repository and the context the RLS pool binds.
func TestGetAndCancelAnotherTenantsOperation(t *testing.T) {
	own, other, opID := uuid.New(), uuid.New(), uuid.New()
	admin := auth.WithPrincipal(context.Background(), &auth.Principal{Subject: "admin", TenantID: own, Roles: []string{apiutil.RolePlatformAdmin}})
	member := auth.WithPrincipal(context.Background(), &auth.Principal{Subject: "u1", TenantID: own, Roles: []string{apiutil.RoleTenantAdmin}})

	cases := []struct {
		name     string
		ctx      context.Context
		named    uuid.UUID
		want     uuid.UUID
		wantCode connect.Code
	}{
		{"a platform admin, another tenant", admin, other, other, 0},
		{"a platform admin, its own tenant", admin, own, own, 0},
		{"a platform admin, the bare name", admin, uuid.Nil(), own, 0},
		{"a tenant's member, its own tenant", member, own, own, 0},
		{"a tenant's member, another tenant", member, other, uuid.Nil(), connect.CodePermissionDenied},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, err := ActOnTenant(tc.ctx, tc.named)
			if tc.wantCode != 0 {
				wantCode(t, err, tc.wantCode)
				return
			}
			if err != nil {
				t.Fatalf("ActOnTenant: %v", err)
			}
			var bound []uuid.UUID
			bind := func(ctx context.Context) {
				tid, err := auth.EffectiveTenant(ctx)
				if err != nil {
					t.Fatal(err)
				}
				bound = append(bound, tid)
			}
			fr := &fakeRepo{
				getFn: func(ctx context.Context, id, tenantID uuid.UUID) (Operation, error) {
					bind(ctx)
					return Operation{OperationID: id, TenantID: tenantID, State: StateRunning}, nil
				},
				cancelFn: func(ctx context.Context, _, _ uuid.UUID) error {
					bind(ctx)
					return nil
				},
			}
			authz := allowAuthorizer()
			h := NewHandler(fr, authz)
			if _, err := h.GetOperation(ctx, opID); err != nil {
				t.Fatalf("get: %v", err)
			}
			if err := h.CancelOperation(ctx, opID); err != nil {
				t.Fatalf("cancel: %v", err)
			}
			if fr.lastGet.tenantID != tc.want || fr.lastCancel.tenantID != tc.want {
				t.Errorf("read tenant %v, cancelled in %v, want %v", fr.lastGet.tenantID, fr.lastCancel.tenantID, tc.want)
			}
			for _, b := range bound {
				if b != tc.want {
					t.Errorf("repository ran acting on %v, want %v", b, tc.want)
				}
			}
			for _, c := range authz.calls {
				if c.resource.TenantID != tc.want {
					t.Errorf("authorized on %v, want %v", c.resource.TenantID, tc.want)
				}
			}
		})
	}
}

// Listing a named tenant's operations read rows the RLS pool filtered away:
// the tenant reached the query's arguments but not the context the pool binds
// the session to. The repository runs acting on the listed tenant.
func TestListAnotherTenantActsOnIt(t *testing.T) {
	own, other := uuid.New(), uuid.New()
	admin := auth.WithPrincipal(context.Background(), &auth.Principal{Subject: "admin", TenantID: own, Roles: []string{apiutil.RolePlatformAdmin}})
	var listed, counted uuid.UUID
	fr := &fakeRepo{
		listFn: func(ctx context.Context, _ ListArgs) ([]Operation, string, error) {
			listed, _ = auth.EffectiveTenant(ctx)
			return nil, "", nil
		},
		countFn: func(ctx context.Context, _ ListArgs) ([]FacetCount, error) {
			counted, _ = auth.EffectiveTenant(ctx)
			return nil, nil
		},
	}
	h := NewHandler(fr, allowAuthorizer())
	in := ListInput{PageSize: 10, TenantID: other}
	if _, _, err := h.ListOperations(admin, in); err != nil {
		t.Fatal(err)
	}
	if _, err := h.CountOperationFacets(admin, in); err != nil {
		t.Fatal(err)
	}
	if listed != other || counted != other {
		t.Errorf("listed acting on %v, counted on %v, want %v", listed, counted, other)
	}
}
