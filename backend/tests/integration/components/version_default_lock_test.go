//go:build integration

package components

import (
	"testing"
	"time"

	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/eventingest"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"

	"uuid"
)

// defaultRetention is the bucket default the tests lock versions by.
const defaultRetention = time.Hour

// A version is locked by its bucket's default retention on the promote
// itself, whichever path promotes it: CompleteObject, the storage event or
// the reconciler. It used to be locked only after a CompleteObject commit.
func TestEveryPromotePathLocksAVersionByTheBucketDefault(t *testing.T) {
	t.Parallel()
	v := seedVersionedFixture(t)
	mustExec(t, v.ctx, v.pool, `UPDATE buckets SET object_lock_enabled = true,
		object_lock_default_mode = 'GOVERNANCE', object_lock_default_retention_seconds = $2 WHERE name = $1`,
		v.f.bucket, int64(defaultRetention.Seconds()))
	sm := statemachine.New(v.pool)
	q := sqlc.New(v.pool)

	byRPC := uploadThrough(t, v.ctx, v.h, v.f, []byte("first")).Object.ObjectID
	second := uploadThrough(t, v.ctx, v.h, v.f, []byte("second, by CompleteObject"))
	v.wantLocked(t, "CompleteObject", second.VersionID)

	third := []byte("third, by its event")
	byEvent := register(t, v.ctx, v.h, v.f, third)
	etag := putThrough(t, v.ctx, byEvent, third)
	ingest := &eventingest.PromoteHandler{
		Lookup: q, Transitioner: sm, Versions: q, VersionPromoter: sm,
		Events: worker.NewEventRecorder(zap.NewNop()), Logger: zap.NewNop(),
	}
	if err := ingest.Handle(v.ctx, eventingest.CloudEvent{
		ID: uuid.NewV7().String(), Type: eventingest.EventTypeUploaded,
		SubjectFields: eventingest.SubjectFields{
			TenantID: v.f.tenantID.String(), Collection: v.f.collection, Key: versionUploadKey,
			StoragePath: v.versionKey(t, byEvent.VersionID), Bucket: v.f.bucket,
			Etag: etag, SizeBytes: int64(len(third)),
		},
	}); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	v.wantLocked(t, "the storage event", byEvent.VersionID)

	fourth := []byte("fourth, by the reconciler")
	byReconciler := register(t, v.ctx, v.h, v.f, fourth)
	putThrough(t, v.ctx, byReconciler, fourth)
	v.expirePending(t)
	runTick(t, v.ctx, worker.NewReconcilerV2(sm,
		adapters.NewReconcilerProbe(q, v.store.objects),
		worker.ReconcilerV2Config{PendingGraceTTL: time.Second, SettleGrace: time.Second, Events: worker.NewEventRecorder(zap.NewNop())},
		zap.NewNop()))
	if got := v.currentVersion(t, byRPC); got != byReconciler.VersionID {
		t.Fatalf("current version %v, want the reconciler's promote of %v", got, byReconciler.VersionID)
	}
	v.wantLocked(t, "the reconciler", byReconciler.VersionID)
}

// wantLocked checks versionID holds a GOVERNANCE retention of about the
// bucket's default.
func (v versionedFixture) wantLocked(t *testing.T, path string, versionID uuid.UUID) {
	t.Helper()
	var mode string
	var until time.Time
	if err := v.pool.QueryRow(v.ctx, `SELECT mode::text, retain_until FROM object_locks WHERE version_id = $1`, versionID).Scan(&mode, &until); err != nil {
		t.Fatalf("a version promoted by %s has no lock: %v", path, err)
	}
	if left := time.Until(until); mode != "GOVERNANCE" || left <= 0 || left > defaultRetention {
		t.Errorf("a version promoted by %s is locked %s for %v, want GOVERNANCE for up to %v", path, mode, left, defaultRetention)
	}
}
