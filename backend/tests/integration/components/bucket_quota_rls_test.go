//go:build integration

package components

import (
	"context"
	"strings"
	"testing"
	"uuid"

	"connectrpc.com/connect/v2"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/quotah"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/apiutil"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/middleware"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
	"github.com/oleg-tkachuk/paladin/backend/tests/objectrow"
)

// A bucket quota used to be a `quotas` row with tenant_id NULL, under a tenant
// isolation policy no NULL could satisfy. Through the runtime pool it could be
// neither written nor read, and the upload check never saw it — a bucket cap
// was not enforced at all, while every component test, run as a superuser,
// passed. This drives the whole life of one bucket quota through a
// NOBYPASSRLS pool: set, read, charged on promote, enforced, reset.
func TestBucketQuota_SetReadChargeEnforceResetUnderRLS(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	admin := startPostgres(t)
	f := seedFixture(t, ctx, admin)

	var backendID, bucketName string
	if err := admin.QueryRow(ctx,
		`SELECT sb.name, b.name
		   FROM collections c
		   JOIN buckets b           ON b.id = c.bucket_id
		   JOIN storage_backends sb ON sb.id = b.backend_id
		  WHERE c.id = $1`, f.collectionID).Scan(&backendID, &bucketName); err != nil {
		t.Fatalf("lookup binding: %v", err)
	}

	pool := rlsPool(t, ctx, admin)
	q := sqlc.New(pool)
	quotas := adapters.NewQuotaRepoV2(q, pool)
	h := quotah.NewHandler(quotas, quotaResetAllow{})

	operator := auth.WithPrincipal(ctx, &auth.Principal{
		Subject:  "operator",
		TenantID: uuid.New(), // a platform admin from a tenant of its own
		Roles:    []string{apiutil.RolePlatformAdmin},
	})
	uploader := auth.WithPrincipal(ctx, &auth.Principal{TenantID: f.tenantID})

	// Before anybody sets one: no caps, told from a bucket that is not there.
	caps, err := h.GetBucketQuota(operator, backendID, bucketName)
	if err != nil {
		t.Fatalf("GetBucketQuota (never set): %v", err)
	}
	if want := (admindomain.Quota{BackendID: backendID, BucketName: bucketName}); *caps != want {
		t.Errorf("never set = %+v, want %+v", *caps, want)
	}
	if _, err := h.GetBucketQuota(operator, backendID, bucketName+"-absent"); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("no such bucket: err = %v, want NotFound", err)
	}

	// One admission a day, so a single charged upload reaches the cap. Created
	// at the version just answered.
	const objectsPerDay = 1
	caps.MaxObjectsPerDay = new(int64(objectsPerDay))
	set, err := h.SetQuota(operator, *caps, []string{quotah.CapMaxObjectsPerDay})
	if err != nil {
		t.Fatalf("SetQuota (bucket): %v", err)
	}
	if set.BackendID != backendID || set.BucketName != bucketName || set.TenantID != uuid.Nil() {
		t.Errorf("SetQuota returned %+v, want the bucket scope", set)
	}

	got, err := h.GetBucketQuota(operator, backendID, bucketName)
	if err != nil {
		t.Fatalf("GetBucketQuota: %v", err)
	}
	if *got.MaxObjectsPerDay != objectsPerDay {
		t.Errorf("max_objects_per_day = %d, want %d", *got.MaxObjectsPerDay, objectsPerDay)
	}

	check := &middleware.QuotaSoftCheck{
		Reader:           quotas,
		Bindings:         adapters.NewObjectRepo(q, pool),
		UploadProcedures: map[string]struct{}{uploadProc: {}},
	}
	parent := "tenants/" + f.tenantID.String() + "/collections/" + f.collection
	upload := &uploadRequest{parent: parent, sizeHint: 1}

	if err := check.CheckUpload(uploader, uploadProc, upload); err != nil {
		t.Fatalf("first upload refused before any charge: %v", err)
	}

	// The promote path charges the bucket through the uploader's own session.
	objectID := seedObject(t, ctx, admin, objectrow.Row{
		TenantID: f.tenantID, CollectionID: f.collectionID, Path: "k-" + uuid.New().String()[:8],
		SizeBytes: objectrow.Ptr[int64](10),
	})
	if err := quotas.OnObjectPromoted(uploader, f.tenantID, objectID, 10); err != nil {
		t.Fatalf("OnObjectPromoted: %v", err)
	}
	charged, err := h.GetBucketQuota(operator, backendID, bucketName)
	if err != nil {
		t.Fatalf("GetBucketQuota after charge: %v", err)
	}
	if charged.UsageObjectsToday != 1 || charged.UsageObjectCount != 1 {
		t.Fatalf("bucket usage after one promote = %d today / %d total, want 1 / 1",
			charged.UsageObjectsToday, charged.UsageObjectCount)
	}

	err = check.CheckUpload(uploader, uploadProc, upload)
	if connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Fatalf("code = %v, want ResourceExhausted from the bucket's daily cap", connect.CodeOf(err))
	}
	if !strings.Contains(err.Error(), "bucket daily quota exceeded") {
		t.Errorf("message %q should name the bucket's daily cap", err)
	}

	if err := h.ResetUsage(operator, set.QuotaID); err != nil {
		t.Fatalf("ResetUsage (bucket): %v", err)
	}
	if err := check.CheckUpload(uploader, uploadProc, upload); err != nil {
		t.Errorf("upload refused after the daily counters were reset: %v", err)
	}
}

// What the migration took away: a tenant quota is the only shape `quotas`
// holds now, and it still upserts and reads back through the runtime pool.
func TestTenantQuota_StillUpsertsUnderRLS(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	admin := startPostgres(t)
	f := seedFixture(t, ctx, admin)
	pool := rlsPool(t, ctx, admin)
	h := quotah.NewHandler(adapters.NewQuotaRepoV2(sqlc.New(pool), pool), quotaResetAllow{})

	owner := auth.WithPrincipal(ctx, &auth.Principal{
		Subject:  "operator",
		TenantID: f.tenantID,
		Roles:    []string{apiutil.RolePlatformAdmin},
	})
	const maxObjects = 7
	if _, err := h.SetQuota(owner, admindomain.Quota{TenantID: f.tenantID, MaxObjectCount: new(int64(maxObjects))}, []string{quotah.CapMaxObjectCount}); err != nil {
		t.Fatalf("SetQuota (tenant): %v", err)
	}
	got, err := h.GetTenantQuota(owner, f.tenantID)
	if err != nil {
		t.Fatalf("GetTenantQuota: %v", err)
	}
	if *got.MaxObjectCount != maxObjects {
		t.Errorf("max_object_count = %d, want %d", *got.MaxObjectCount, maxObjects)
	}
}

// Through the runtime pool a tenant that never had a quota set is told from a
// tenant that is not there, and its quota is created at the version answered.
func TestTenantQuota_NeverSetIsToldFromNoTenantUnderRLS(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	admin := startPostgres(t)
	f := seedFixture(t, ctx, admin)
	pool := rlsPool(t, ctx, admin)
	h := quotah.NewHandler(adapters.NewQuotaRepoV2(sqlc.New(pool), pool), quotaResetAllow{})
	operator := auth.WithPrincipal(ctx, &auth.Principal{
		Subject:  "operator",
		TenantID: uuid.New(), // a platform admin from a tenant of its own
		Roles:    []string{apiutil.RolePlatformAdmin},
	})

	got, err := h.GetTenantQuota(operator, f.tenantID)
	if err != nil {
		t.Fatalf("GetTenantQuota (never set): %v", err)
	}
	if want := (admindomain.Quota{TenantID: f.tenantID}); *got != want {
		t.Errorf("never set = %+v, want %+v", *got, want)
	}
	if _, err := h.GetTenantQuota(operator, uuid.New()); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("no such tenant: err = %v, want NotFound", err)
	}
	got.MaxObjectCount = new(int64(1))
	if _, err := h.SetQuota(operator, *got, []string{quotah.CapMaxObjectCount}); err != nil {
		t.Errorf("SetQuota at the version answered: %v", err)
	}
}
