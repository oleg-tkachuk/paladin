//go:build integration

package components

import (
	"testing"
	"uuid"

	"connectrpc.com/connect/v2"

	"github.com/oleg-tkachuk/paladin/backend/internal/middleware"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
)

// versionQuotaFixture is a versioned fixture whose handler charges a tenant
// quota, and the quota's id.
type versionQuotaFixture struct {
	versionedFixture
	quotaID uuid.UUID
}

func seedVersionQuotaFixture(t *testing.T) versionQuotaFixture {
	t.Helper()
	v := seedVersionedFixture(t)
	quotaID := uuid.New()
	mustExec(t, v.ctx, v.pool, `INSERT INTO quotas (id, tenant_id) VALUES ($1, $2)`, quotaID, v.f.tenantID)
	v.h.SetQuotaUpdater(adapters.NewQuotaRepoV2(sqlc.New(v.pool), v.pool))
	return versionQuotaFixture{versionedFixture: v, quotaID: quotaID}
}

// usage is the quota's stored bytes and objects.
func (v versionQuotaFixture) usage(t *testing.T) (int64, int64) {
	t.Helper()
	return quotaUsage(t, v.ctx, v.pool, v.quotaID)
}

// reconcile recomputes usage and fails when it had to correct the quota:
// the charges and credits were expected to keep it exact.
func (v versionQuotaFixture) reconcile(t *testing.T) {
	t.Helper()
	n, err := adapters.NewQuotaReconcileRepo(v.pool).ReconcileUsage(v.ctx)
	if err != nil {
		t.Fatalf("ReconcileUsage: %v", err)
	}
	if n != 0 {
		bytes, count := v.usage(t)
		t.Errorf("the reconciler corrected %d rows to %d bytes / %d objects", n, bytes, count)
	}
}

// Every version stores its bytes: two versions of one key charge both sizes
// and one object, and the reconciler agrees (ADR-0054).
func TestVersionsChargeTheirBytesAndOneObject(t *testing.T) {
	t.Parallel()
	v := seedVersionQuotaFixture(t)
	first, second := []byte("first"), []byte("second, longer")
	twoVersions(t, v.versionedFixture, first, second)

	want := int64(len(first) + len(second))
	if bytes, count := v.usage(t); bytes != want || count != 1 {
		t.Fatalf("usage = %d bytes / %d objects, want %d / 1", bytes, count, want)
	}
	v.reconcile(t)
}

// Deleting an older version gives its bytes back; the reconciler agrees.
func TestDeletingAVersionCreditsItsBytes(t *testing.T) {
	t.Parallel()
	v := seedVersionQuotaFixture(t)
	first, second := []byte("first"), []byte("second, longer")
	objectID, versions := twoVersions(t, v.versionedFixture, first, second)

	if _, err := v.h.DeleteObjectVersion(v.ctx, v.versionName(objectID, versions[0].id), v.rv(t, objectID), false); err != nil {
		t.Fatalf("DeleteObjectVersion: %v", err)
	}
	if bytes, count := v.usage(t); bytes != int64(len(second)) || count != 1 {
		t.Fatalf("usage = %d bytes / %d objects, want %d / 1", bytes, count, len(second))
	}
	v.reconcile(t)
}

// A trashed object stores nothing in the quota, whatever versions it has.
func TestATrashedObjectsVersionsStoreNothing(t *testing.T) {
	t.Parallel()
	v := seedVersionQuotaFixture(t)
	objectID, _ := twoVersions(t, v.versionedFixture, []byte("first"), []byte("second"))
	mustExec(t, v.ctx, v.pool, `UPDATE objects SET state = 'DELETED' WHERE id = $1`, objectID)

	if _, err := adapters.NewQuotaReconcileRepo(v.pool).ReconcileUsage(v.ctx); err != nil {
		t.Fatalf("ReconcileUsage: %v", err)
	}
	if bytes, count := v.usage(t); bytes != 0 || count != 0 {
		t.Fatalf("usage = %d bytes / %d objects, want 0 / 0", bytes, count)
	}
}

// A tenant at its object cap may upload a new version of a key it holds,
// found through the real object repository, but no new key.
func TestAVersionOfALiveKeyPassesTheObjectCap(t *testing.T) {
	t.Parallel()
	v := seedVersionQuotaFixture(t)
	uploadThrough(t, v.ctx, v.h, v.f, []byte("first"))
	mustExec(t, v.ctx, v.pool, `UPDATE quotas SET max_object_count = 1 WHERE id = $1`, v.quotaID)

	q := sqlc.New(v.pool)
	objects := adapters.NewObjectRepo(q, v.pool)
	check := (&middleware.QuotaSoftCheck{
		Reader:           adapters.NewQuotaRepoV2(q, v.pool),
		UploadProcedures: map[string]struct{}{uploadProc: {}},
	}).WithKeyLookup(objects)
	parent := "tenants/" + v.f.tenantID.String() + "/collections/" + v.f.collection

	if err := check.CheckUpload(v.ctx, uploadProc, &keyedUploadRequest{uploadRequest{parent, 1}, versionUploadKey}); err != nil {
		t.Fatalf("a new version at the object cap: %v", err)
	}
	err := check.CheckUpload(v.ctx, uploadProc, &keyedUploadRequest{uploadRequest{parent, 1}, "other.txt"})
	if connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Fatalf("a new key at the object cap: code %v, want ResourceExhausted", connect.CodeOf(err))
	}
}

type keyedUploadRequest struct {
	uploadRequest
	key string
}

func (r *keyedUploadRequest) GetKey() string { return r.key }

// A credit never drives usage below zero, and leaves what the day admitted;
// a version charge adds no object to either count.
func TestVersionChargeAndCreditCounters(t *testing.T) {
	t.Parallel()
	v := seedVersionQuotaFixture(t)
	objectID := uploadThrough(t, v.ctx, v.h, v.f, []byte("first")).Object.ObjectID
	repo := adapters.NewQuotaRepoV2(sqlc.New(v.pool), v.pool)
	const charged, credited = 10, 1000

	if err := repo.OnVersionStored(v.ctx, v.f.tenantID, objectID, charged); err != nil {
		t.Fatalf("OnVersionStored: %v", err)
	}
	if err := repo.OnVersionDeleted(v.ctx, v.f.tenantID, objectID, credited); err != nil {
		t.Fatalf("OnVersionDeleted: %v", err)
	}
	var bytes, objects, bytesToday, objectsToday int64
	if err := v.pool.QueryRow(v.ctx, `SELECT usage_total_bytes, usage_object_count, usage_bytes_today, usage_objects_today
		  FROM quotas WHERE id = $1`, v.quotaID).Scan(&bytes, &objects, &bytesToday, &objectsToday); err != nil {
		t.Fatalf("read quota: %v", err)
	}
	if bytes != 0 || objects != 1 {
		t.Errorf("usage = %d bytes / %d objects, want 0 / 1", bytes, objects)
	}
	if want := int64(len("first") + charged); bytesToday != want || objectsToday != 1 {
		t.Errorf("admitted today = %d bytes / %d objects, want %d / 1", bytesToday, objectsToday, want)
	}
}
