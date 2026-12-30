//go:build integration

package components

import (
	"context"
	"testing"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/operationh"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
)

// A listing across tenants reads every tenant's operations through row-level
// security, newest first in one order, and pages across the boundary between
// tenants. The policy on operations admitted the acting tenant alone, so the
// listing came back short rather than refused.
func TestOperationsListEveryTenant(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	admin := startPostgres(t)
	tenantA, _ := mkTenant(t, ctx, admin, "shared")
	tenantB, _ := mkTenant(t, ctx, admin, "shared")

	// Interleaved, so an order by tenant would show.
	var want []uuid.UUID
	for _, tenant := range []uuid.UUID{tenantA, tenantB, tenantA, tenantB} {
		id := uuid.NewV7()
		mustExec(t, ctx, admin, `INSERT INTO operations (id, tenant_id, type, state) VALUES ($1, $2, $3, $4)`,
			id, tenant, facetDelete, string(operationh.StateFailed))
		want = append([]uuid.UUID{id}, want...)
	}

	pool := rlsPool(t, ctx, admin)
	repo := adapters.NewOperationRepo(sqlc.New(pool), pool)
	caller := auth.WithPrincipal(ctx, &auth.Principal{TenantID: tenantA})
	everyTenant := auth.WithCrossTenantRead(caller)

	var got []uuid.UUID
	args := operationh.ListArgs{TenantID: tenantA, AllTenants: true, NewestFirst: true, PageSize: onePerPage}
	for range len(want) + 1 {
		page, next, err := repo.List(everyTenant, args)
		if err != nil {
			t.Fatal(err)
		}
		for _, op := range page {
			got = append(got, op.OperationID)
		}
		if next == "" {
			break
		}
		args.AfterID = uuid.MustParse(next)
	}
	if len(got) != len(want) {
		t.Fatalf("listed %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("row %d is %s, want %s", i, got[i], want[i])
		}
	}

	counts, err := repo.CountFacets(everyTenant, operationh.ListArgs{AllTenants: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range counts {
		if c.Count != int64(len(want)) {
			t.Errorf("facet %s=%s counts %d, want %d", c.Facet, c.Value, c.Count, len(want))
		}
	}

	// Without the cross-tenant read the policy still keeps the caller to its
	// own rows, and the widened read never admits a write.
	own, _, err := repo.List(auth.WithActingTenant(caller, tenantA), operationh.ListArgs{AllTenants: true, PageSize: int32(len(want))})
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range own {
		if op.TenantID != tenantA {
			t.Errorf("listed tenant %s's operation without a cross-tenant read", op.TenantID)
		}
	}
	if _, err := pool.Exec(everyTenant, `INSERT INTO operations (id, tenant_id, type, state) VALUES ($1, $2, $3, $4)`,
		uuid.NewV7(), tenantB, facetDelete, string(operationh.StatePending)); err == nil {
		t.Error("a cross-tenant read wrote another tenant's operation")
	}
}
