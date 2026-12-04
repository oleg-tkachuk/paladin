//go:build integration

package integration

import (
	"context"
	"testing"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/operationh"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
	"github.com/oleg-tkachuk/paladin/backend/tests/integration/pgharness"
)

// A principal of one tenant acting on another — a platform admin batching a
// tenant's collection — records the operation as the acting tenant, on the
// runtime pool under row-level security. It used to stamp the principal's own
// tenant, and RLS, scoped to the acting one, refused the row (42501).
func TestSubmit_RecordsTheActingTenantsOperation(t *testing.T) {
	h := pgharness.Setup(t)
	home := mustCreateTenant(t, h.PoolMigrate, "submit-home")
	acting := mustCreateTenant(t, h.PoolMigrate, "submit-acting")
	ops := operationh.NewHandler(adapters.NewOperationRepo(sqlc.New(h.PoolApp), h.PoolApp), allowAll{})

	ctx := auth.WithActingTenant(
		auth.WithPrincipal(context.Background(), &auth.Principal{Subject: "admin", TenantID: home}), acting)
	id, err := ops.Submit(ctx, "BatchRestoreObjects", []byte(`{}`))
	if err != nil {
		t.Fatalf("submit as the acting tenant: %v", err)
	}
	var owner string
	if err := h.PoolMigrate.QueryRow(context.Background(),
		`SELECT tenant_id::text FROM operations WHERE id = $1`, id).Scan(&owner); err != nil {
		t.Fatalf("read operation: %v", err)
	}
	if owner != acting.String() {
		t.Fatalf("operation owned by %s, want the acting tenant %s", owner, acting)
	}
}
