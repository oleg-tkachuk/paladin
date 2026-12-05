package collectionh

import (
	"context"
	"testing"
	"time"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/policyh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/apiutil"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
)

// outsidersRefused is a tenant policy keyed on principal.tenant_id: nobody of
// another tenant manages this tenant's collections, platform admins included.
const outsidersRefused = `forbid (principal, action == Action::"ManageCollection", resource)
unless { principal has tenant_id && resource has tenant_id && principal.tenant_id == resource.tenant_id };`

// policyCacheTTL is how long the engine keeps a compiled policy; one test
// never outlives it.
const policyCacheTTL = time.Minute

// tenantPolicyStore serves one tenant-layer policy for every tenant.
type tenantPolicyStore struct{ policy string }

func (s tenantPolicyStore) Fetch(context.Context, uuid.UUID, string) (cedar.Layers, []byte, string, error) {
	return cedar.Layers{Tenant: s.policy}, []byte(s.policy), "", nil
}

func (tenantPolicyStore) Watch(ctx context.Context) (<-chan cedar.ChangeEvent, error) {
	ch := make(chan cedar.ChangeEvent)
	go func() { <-ctx.Done(); close(ch) }()
	return ch, nil
}

// A cross-tenant platform admin carries its own tenant into Cedar on the
// collection plane, as SimulateAuthz assumes: the simulation and the real
// call give the same answer for a policy that compares principal.tenant_id.
func TestCrossTenantCollectionAuthzMatchesSimulation(t *testing.T) {
	cases := []struct {
		name      string
		policy    string
		wantAllow bool
	}{
		{name: "no tenant policy", policy: "", wantAllow: true},
		{name: "tenant refuses outsiders", policy: outsidersRefused, wantAllow: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			own, target := uuid.New(), uuid.New()
			engine := cedar.NewEngine(tenantPolicyStore{policy: tc.policy}, policyCacheTTL)
			repo := &fakeRepo{getFn: func(_ context.Context, tid uuid.UUID, key string) (Collection, error) {
				return fullKey(tid, key), nil
			}}

			_, err := NewHandler(repo, engine).GetCollection(adminCtx(own), target, "k")
			realAllow := err == nil

			sim, simErr := policyh.NewHandler(engine, tenantPolicyStore{policy: tc.policy}).SimulateAuthz(adminCtx(own), policyh.SimulateAuthzInput{
				PrincipalSubject:  "admin1",
				PrincipalTenantID: own,
				PrincipalRoles:    []string{apiutil.RolePlatformAdmin},
				Action:            cedar.ActionManageCollection.String(),
				ResourceName:      "tenants/" + target.String() + "/collections/k",
			})
			if simErr != nil {
				t.Fatalf("SimulateAuthz: %v", simErr)
			}
			if realAllow != sim.Allowed {
				t.Fatalf("real call allowed=%v (err %v), simulation allowed=%v", realAllow, err, sim.Allowed)
			}
			if realAllow != tc.wantAllow {
				t.Fatalf("allowed=%v, want %v (err %v)", realAllow, tc.wantAllow, err)
			}
		})
	}
}
