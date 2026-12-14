package data

import (
	"testing"
	"uuid"

	"connectrpc.com/connect/v2"

	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
)

func qualifiedOperation(tenant, id uuid.UUID) string {
	return "tenants/" + tenant.String() + "/operations/" + id.String()
}

// A platform admin's batch on another tenant's collection hands back a name
// that carries that tenant, and reading it back acts on that tenant. Anyone
// else naming another tenant's operation is refused before the handler.
func TestOperationNameCarriesTheActingTenant(t *testing.T) {
	op := uuid.New()
	admin := ctxTenant(tenantA, "platform.admin")

	acting, _, err := collectionNameParts(admin, "tenants/"+tenantB.String()+"/collections/docs")
	if err != nil {
		t.Fatal(err)
	}
	name := submittedOperationName(acting, op)
	if want := qualifiedOperation(tenantB, op); name != want {
		t.Fatalf("submitted name = %q, want %q", name, want)
	}
	if got := submittedOperationName(ctxTenant(tenantA), op); got != "operations/"+op.String() {
		t.Errorf("own tenant's name = %q, want the bare form", got)
	}

	ctx, id, err := dataOperationName(admin, name)
	if err != nil || id != op {
		t.Fatalf("admin reading %q: %v, %v", name, id, err)
	}
	if tid, _ := auth.EffectiveTenant(ctx); tid != tenantB {
		t.Errorf("admin acts on %v, want %v", tid, tenantB)
	}

	if _, _, err := dataOperationName(ctxTenant(tenantA), name); code(err) != connect.CodePermissionDenied {
		t.Errorf("another tenant's member: code %v, want permission_denied", code(err))
	}
	ctx, _, err = dataOperationName(ctxTenant(tenantA), qualifiedOperation(tenantA, op))
	if err != nil {
		t.Fatalf("own tenant, qualified: %v", err)
	}
	if tid, _ := auth.EffectiveTenant(ctx); tid != tenantA {
		t.Errorf("own tenant acts on %v", tid)
	}
}

// One DismissOperations names one tenant: the bare form is the caller's own,
// so mixing it with another tenant's name is refused in either order rather
// than dismissing both in one tenant.
func TestOperationNamesMustNameOneTenant(t *testing.T) {
	bare, other := "operations/"+uuid.New().String(), qualifiedOperation(tenantB, uuid.New())
	for _, names := range [][]string{{bare, other}, {other, bare}} {
		ctx := ctxTenant(tenantA, "platform.admin")
		var err error
		for _, n := range names {
			if ctx, _, err = dataOperationName(ctx, n); err != nil {
				break
			}
		}
		if code(err) != connect.CodePermissionDenied {
			t.Errorf("%v: code %v, want permission_denied", names, code(err))
		}
	}
}
