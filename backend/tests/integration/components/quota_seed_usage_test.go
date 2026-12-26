//go:build integration

package components

import (
	"context"
	"testing"
	"uuid"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/quotah"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/apiutil"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
	"github.com/oleg-tkachuk/paladin/backend/tests/objectrow"
)

// A quota set where none was stored answered usage 0 until the reconciler's
// next tick, however much the scope already stored, and the upload check
// enforced the cap against that 0. The new row now starts at what the scope
// stores: its AVAILABLE objects with the bytes of their older versions, as the
// reconciler counts them. Run under the runtime role, by a platform admin from
// a tenant of its own.
func TestNewQuotaStartsAtTheScopesStoredUsage(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	admin := startPostgres(t)
	f := seedFixture(t, ctx, admin)

	// Two stored objects count, with the bytes of their older versions; a
	// deleted one does not, nor do its versions.
	const firstSize, secondSize, deletedSize, olderSize int64 = 10, 32, 1000, 500
	const wantCount, wantBytes = 2, firstSize + secondSize + 2*olderSize
	for _, row := range []objectrow.Row{
		{SizeBytes: objectrow.Ptr(firstSize)},
		{SizeBytes: objectrow.Ptr(secondSize)},
		{SizeBytes: objectrow.Ptr(deletedSize), State: string(statemachine.StateDeleted)},
	} {
		row.TenantID, row.CollectionID, row.Path = f.tenantID, f.collectionID, "k-"+uuid.New().String()[:8]
		seedVersionsOfEachKind(t, ctx, admin, seedObject(t, ctx, admin, row), olderSize)
	}

	pool := rlsPool(t, ctx, admin)
	h := quotah.NewHandler(adapters.NewQuotaRepoV2(sqlc.New(pool), pool), quotaResetAllow{})
	operator := auth.WithPrincipal(ctx, &auth.Principal{
		Subject:  "operator",
		TenantID: uuid.New(),
		Roles:    []string{apiutil.RolePlatformAdmin},
	})
	const maxObjects = 100
	for name, scope := range map[string]admindomain.Quota{
		"tenant": {TenantID: f.tenantID},
		"bucket": {BackendID: f.backend, BucketName: f.bucket},
	} {
		t.Run(name, func(t *testing.T) {
			scope.MaxObjectCount = new(int64(maxObjects))
			got, err := h.SetQuota(operator, scope, []string{quotah.CapMaxObjectCount})
			if err != nil {
				t.Fatalf("SetQuota: %v", err)
			}
			if got.UsageObjectCount != wantCount || got.UsageTotalBytes != wantBytes {
				t.Errorf("usage = %d objects / %d bytes, want %d / %d",
					got.UsageObjectCount, got.UsageTotalBytes, wantCount, wantBytes)
			}
		})
	}

	n, err := adapters.NewQuotaReconcileRepo(admin).ReconcileUsage(ctx)
	if err != nil {
		t.Fatalf("ReconcileUsage: %v", err)
	}
	if n != 0 {
		t.Errorf("the reconciler corrected %d new quotas, want 0", n)
	}
}

// seedVersionsOfEachKind gives the object an older version of olderSize bytes,
// the only one that adds to its stored bytes, and one of each kind that does
// not: the current version, whose key the object reads as, an upload still
// PENDING and a delete marker.
func seedVersionsOfEachKind(t *testing.T, ctx context.Context, pool *pgxpool.Pool, objectID uuid.UUID, olderSize int64) {
	t.Helper()
	mustExec(t, ctx, pool, `INSERT INTO object_versions (tenant_id, object_id, size_bytes, storage_key)
		SELECT tenant_id, id, size_bytes, storage_key FROM objects WHERE id = $1`, objectID)
	mustExec(t, ctx, pool, `INSERT INTO object_versions (tenant_id, object_id, size_bytes, storage_key)
		SELECT tenant_id, id, $2, tenant_id || '/_older/' || id FROM objects WHERE id = $1`, objectID, olderSize)
	mustExec(t, ctx, pool, `INSERT INTO object_versions
			(tenant_id, object_id, state, size_bytes, storage_key, presign_expires_at, upload_bucket_id)
		SELECT tenant_id, id, 'PENDING', $2, tenant_id || '/_pending/' || id, now() + interval '1 hour', placement_bucket_id
		  FROM objects WHERE id = $1`, objectID, olderSize)
	mustExec(t, ctx, pool, `INSERT INTO object_versions (tenant_id, object_id, is_delete_marker)
		SELECT tenant_id, id, true FROM objects WHERE id = $1`, objectID)
}
