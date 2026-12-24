package admin

import (
	"context"
	"slices"
	"testing"
	"uuid"

	"connectrpc.com/connect/v2"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/apiutil"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	pb "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/admin/v1"
)

// dismissing records what DismissOperations reached the handler with.
type dismissing struct {
	failingOperation
	ids    []uuid.UUID
	tenant uuid.UUID
}

func (d *dismissing) DismissOperations(ctx context.Context, ids []uuid.UUID) (int64, error) {
	d.ids = ids
	d.tenant, _ = auth.EffectiveTenant(ctx)
	return int64(len(ids)), nil
}

func TestDismissOperationsActsInTheTenantTheNamesCarry(t *testing.T) {
	own, other := uuid.New(), uuid.New()
	first, second := uuid.New(), uuid.New()
	in := func(tenant uuid.UUID, id uuid.UUID) string {
		return "tenants/" + tenant.String() + "/operations/" + id.String()
	}
	for name, tc := range map[string]struct {
		roles  []string
		names  []string
		tenant uuid.UUID
		code   connect.Code
	}{
		"bare names are the caller's":               {nil, []string{"operations/" + first.String(), "operations/" + second.String()}, own, 0},
		"a bare name beside one of the caller's":    {nil, []string{"operations/" + first.String(), in(own, second)}, own, 0},
		"an admin in another tenant":                {[]string{apiutil.RolePlatformAdmin}, []string{in(other, first), in(other, second)}, other, 0},
		"another tenant without the role":           {nil, []string{in(other, first)}, uuid.Nil(), connect.CodePermissionDenied},
		"names of two tenants, even for an admin":   {[]string{apiutil.RolePlatformAdmin}, []string{in(own, first), in(other, second)}, uuid.Nil(), connect.CodePermissionDenied},
		"one malformed name among well-formed ones": {nil, []string{"operations/" + first.String(), "operations/nope"}, uuid.Nil(), connect.CodeInvalidArgument},
	} {
		t.Run(name, func(t *testing.T) {
			h := &dismissing{}
			ctx := auth.WithPrincipal(t.Context(), &auth.Principal{Subject: "u1", TenantID: own, Roles: tc.roles})
			resp, err := (&OperationServer{H: h}).DismissOperations(ctx, &pb.DismissOperationsRequest{Names: tc.names})
			if tc.code != 0 {
				if connect.CodeOf(err) != tc.code || h.ids != nil {
					t.Errorf("error %v, handler asked for %v; want %v and nothing", err, h.ids, tc.code)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(h.ids, []uuid.UUID{first, second}) || h.tenant != tc.tenant || resp.GetDismissedCount() != 2 {
				t.Errorf("dismissed %v in %s, answered %d", h.ids, h.tenant, resp.GetDismissedCount())
			}
		})
	}
	t.Run("no principal", func(t *testing.T) {
		_, err := (&OperationServer{H: &dismissing{}}).DismissOperations(t.Context(), &pb.DismissOperationsRequest{Names: []string{"operations/" + first.String()}})
		if connect.CodeOf(err) != connect.CodeUnauthenticated {
			t.Errorf("error %v, want Unauthenticated", err)
		}
	})
}
