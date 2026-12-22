//go:build integration

package components

import (
	"net/http"
	"testing"
	"time"

	"go.uber.org/zap"

	objecth "github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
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

// An object's first promote records its first version on the promote's own
// transaction, whichever path promotes it: one version, current, owning the
// object's key and locked by the bucket's default. A bucket without
// versioning records none.
func TestEveryPromotePathRecordsTheFirstVersion(t *testing.T) {
	t.Parallel()
	promotes := map[string]func(t *testing.T, v versionedFixture, out *objecth.UploadObjectOutput, etag string, size int64){
		"CompleteObject": func(t *testing.T, v versionedFixture, out *objecth.UploadObjectOutput, _ string, _ int64) {
			t.Helper()
			if _, err := v.h.CompleteObject(v.ctx, objecth.CompleteObjectInput{Collection: v.f.collection, ObjectID: out.Object.ObjectID.String()}); err != nil {
				t.Fatalf("CompleteObject: %v", err)
			}
		},
		"the storage event": func(t *testing.T, v versionedFixture, out *objecth.UploadObjectOutput, etag string, size int64) {
			t.Helper()
			q, sm := sqlc.New(v.pool), statemachine.New(v.pool)
			ingest := &eventingest.PromoteHandler{
				Lookup: q, Transitioner: sm, Versions: q, VersionPromoter: sm,
				Events: worker.NewEventRecorder(zap.NewNop()), Logger: zap.NewNop(),
			}
			if err := ingest.Handle(v.ctx, eventingest.CloudEvent{
				ID: uuid.NewV7().String(), Type: eventingest.EventTypeUploaded,
				SubjectFields: eventingest.SubjectFields{
					TenantID: v.f.tenantID.String(), Collection: v.f.collection, Key: versionUploadKey,
					StoragePath: v.objectKey(t, out.Object.ObjectID), Bucket: v.f.bucket,
					Etag: etag, SizeBytes: size,
				},
			}); err != nil {
				t.Fatalf("Handle: %v", err)
			}
		},
		"the reconciler": func(t *testing.T, v versionedFixture, out *objecth.UploadObjectOutput, _ string, _ int64) {
			t.Helper()
			mustExec(t, v.ctx, v.pool, `UPDATE objects SET presign_expires_at = now() - interval '1 hour' WHERE id = $1`, out.Object.ObjectID)
			runTick(t, v.ctx, worker.NewReconcilerV2(statemachine.New(v.pool),
				adapters.NewReconcilerProbe(sqlc.New(v.pool), v.store.objects),
				worker.ReconcilerV2Config{PendingGraceTTL: time.Second, SettleGrace: time.Second, Events: worker.NewEventRecorder(zap.NewNop())},
				zap.NewNop()))
		},
	}
	for name, promote := range promotes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			v := seedVersionedFixture(t)
			mustExec(t, v.ctx, v.pool, `UPDATE buckets SET object_lock_enabled = true,
				object_lock_default_mode = 'GOVERNANCE', object_lock_default_retention_seconds = $2 WHERE name = $1`,
				v.f.bucket, int64(defaultRetention.Seconds()))
			body := []byte("first, by " + name)
			out := register(t, v.ctx, v.h, v.f, body)
			etag := putThrough(t, v.ctx, out, body)
			promote(t, v, out, etag, int64(len(body)))

			rows := objectVersions(t, v.ctx, v.pool, out.Object.ObjectID)
			if len(rows) != 1 {
				t.Fatalf("versions = %+v, want one", rows)
			}
			id := v.currentVersion(t, out.Object.ObjectID)
			if id == uuid.Nil() {
				t.Fatal("the first version is not current")
			}
			if got, want := v.versionKey(t, id), v.objectKey(t, out.Object.ObjectID); got != want {
				t.Errorf("the first version owns %q, want the object's key %q", got, want)
			}
			v.wantLocked(t, name, id)
		})
	}
	t.Run("versioning off", func(t *testing.T) {
		t.Parallel()
		v := seedVersionedFixture(t)
		mustExec(t, v.ctx, v.pool, `UPDATE buckets SET versioning_enabled = false WHERE name = $1`, v.f.bucket)
		objectID := uploadThrough(t, v.ctx, v.h, v.f, []byte("unversioned")).Object.ObjectID
		if rows := objectVersions(t, v.ctx, v.pool, objectID); len(rows) != 0 {
			t.Fatalf("versions = %+v, want none without versioning", rows)
		}
	})
}

// objectKey is the storage key the object row names.
func (v versionedFixture) objectKey(t *testing.T, objectID uuid.UUID) string {
	t.Helper()
	return scanKey(t, v.ctx, v.pool, `SELECT storage_key FROM objects WHERE id = $1`, objectID)
}

// A write through the still-valid URL of a version no longer current is
// refused by the storage itself: the URL is signed for its checksum and
// If-None-Match, and the version's bytes are at the key, so nothing is
// written that no version records. (Other bytes fail the signature first.)
func TestANoncurrentVersionsURLWritesNothing(t *testing.T) {
	t.Parallel()
	v := seedVersionedFixture(t)
	first := []byte("first")
	out := uploadThrough(t, v.ctx, v.h, v.f, first)
	uploadThrough(t, v.ctx, v.h, v.f, []byte("second"))

	status, _ := (signedPut{url: out.URL, headers: out.Headers, body: first}).put(t, v.ctx)
	if status != http.StatusPreconditionFailed {
		t.Fatalf("a PUT through a noncurrent version's URL = %d, want %d", status, http.StatusPreconditionFailed)
	}
	rows := objectVersions(t, v.ctx, v.pool, out.Object.ObjectID)
	if len(rows) != 2 {
		t.Fatalf("versions = %+v, want the two uploads", rows)
	}
}
