//go:build integration

package components

import (
	"context"
	"strings"
	"testing"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/tenanth"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
)

// TestCreateDedicatedTenantProvisionsBucket proves ADR-0015 Phase 1
// provisioning: CreateTenant with storage_layout="dedicated" inserts, in the
// same tx, a pending bucket owned by the tenant plus a default binding to it.
// The (backend-routed) bucket reconciler then creates it physically.
func TestCreateDedicatedTenantProvisionsBucket(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)

	const backendID = "be-dedicated"
	mustExec(t, ctx, pool, `INSERT INTO storage_backends (name, kind) VALUES ($1, 's3-compatible')`, backendID)

	repo := adapters.NewTenantRepo(sqlc.New(pool), pool)
	tid := uuid.New()
	hex := uuid.New().String()[:8]
	tn, err := repo.Create(ctx, tenanth.CreateTenantArgs{
		TenantID:         tid,
		Slug:             "ded-" + hex,
		DisplayName:      "dedicated-" + hex,
		StorageLayout:    "dedicated",
		DedicatedBackend: backendID,
	})
	if err != nil {
		t.Fatalf("create dedicated tenant: %v", err)
	}
	if tn.StorageLayout != "dedicated" {
		t.Fatalf("storage_layout = %q, want dedicated", tn.StorageLayout)
	}

	wantBucket := "paladin-" + tid.String()

	// A pending bucket owned by the tenant exists on the chosen backend.
	var (
		gotBackend, gotState string
		gotOwner             uuid.UUID
	)
	if err := pool.QueryRow(ctx,
		`SELECT sb.name, b.provision_state, b.owner_tenant_id
		   FROM buckets b
		   JOIN storage_backends sb ON sb.id = b.backend_id
		  WHERE b.name = $1`,
		wantBucket,
	).Scan(&gotBackend, &gotState, &gotOwner); err != nil {
		t.Fatalf("read provisioned bucket %q: %v", wantBucket, err)
	}
	if gotBackend != backendID {
		t.Fatalf("bucket backend = %q, want %q", gotBackend, backendID)
	}
	if gotState != "pending" {
		t.Fatalf("bucket provision_state = %q, want pending (the reconciler provisions it)", gotState)
	}
	if gotOwner != tid {
		t.Fatalf("bucket owner_tenant_id = %s, want %s", gotOwner, tid)
	}

	// The tenant's default binding points at its dedicated bucket.
	var bindBackend, bindBucket string
	if err := pool.QueryRow(ctx,
		`SELECT sb.name, b.name
		   FROM tenant_default_bindings tdb
		   JOIN buckets b           ON b.id = tdb.bucket_id
		   JOIN storage_backends sb ON sb.id = b.backend_id
		  WHERE tdb.tenant_id = $1`,
		tid,
	).Scan(&bindBackend, &bindBucket); err != nil {
		t.Fatalf("read default binding: %v", err)
	}
	if bindBackend != backendID || bindBucket != wantBucket {
		t.Fatalf("default binding = (%s, %s), want (%s, %s)", bindBackend, bindBucket, backendID, wantBucket)
	}
}

// A row already holding the dedicated bucket's name is a leftover, not this
// tenant's bucket: the create is refused, and nothing of the tenant is left.
func TestCreateDedicatedTenantOnATakenBucketNameIsRefused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)

	const backendID = "be-dedicated-taken"
	mustExec(t, ctx, pool, `INSERT INTO storage_backends (name, kind) VALUES ($1, 's3-compatible')`, backendID)
	tid := uuid.New()
	other, _ := mkTenant(t, ctx, pool, "shared")
	mustExec(t, ctx, pool,
		`INSERT INTO buckets (backend_id, name, owner_tenant_id) SELECT id, $2, $3 FROM storage_backends WHERE name = $1`,
		backendID, tenanth.DedicatedBucketName(tid), other)

	repo := adapters.NewTenantRepo(sqlc.New(pool), pool)
	hex := uuid.New().String()[:8]
	_, err := repo.Create(ctx, tenanth.CreateTenantArgs{
		TenantID:         tid,
		Slug:             "ded-" + hex,
		DisplayName:      "dedicated-" + hex,
		StorageLayout:    "dedicated",
		DedicatedBackend: backendID,
	})
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("create on a taken bucket name = %v, want an already-exists refusal", err)
	}
	var tenants int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM tenants WHERE id = $1`, tid).Scan(&tenants); err != nil {
		t.Fatal(err)
	}
	if tenants != 0 {
		t.Errorf("the refused create left %d tenant rows", tenants)
	}
}
