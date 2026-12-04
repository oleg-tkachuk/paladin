//go:build integration

package components

import (
	"context"
	"testing"
	"uuid"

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
// stores: its AVAILABLE objects, as the reconciler counts them. Run under the
// runtime role, by a platform admin from a tenant of its own.
func TestNewQuotaStartsAtTheScopesStoredUsage(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	admin := startPostgres(t)
	f := seedFixture(t, ctx, admin)

	// Two stored objects count; a deleted one does not.
	const firstSize, secondSize, deletedSize int64 = 10, 32, 1000
	const wantCount, wantBytes = 2, firstSize + secondSize
	for _, row := range []objectrow.Row{
		{SizeBytes: objectrow.Ptr(firstSize)},
		{SizeBytes: objectrow.Ptr(secondSize)},
		{SizeBytes: objectrow.Ptr(deletedSize), State: string(statemachine.StateDeleted)},
	} {
		row.TenantID, row.CollectionID, row.Path = f.tenantID, f.collectionID, "k-"+uuid.New().String()[:8]
		seedObject(t, ctx, admin, row)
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
}
