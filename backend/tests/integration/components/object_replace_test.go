//go:build integration

package components

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"testing"
	"time"
	"uuid"

	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	"github.com/oleg-tkachuk/paladin/backend/internal/checksum"
	"github.com/oleg-tkachuk/paladin/backend/internal/eventingest"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
)

// A replace that CompleteObject never finishes is finished by whichever path
// promotes the version, the storage event's or the reconciler's, and it
// deletes the replaced version there as the RPC does (ADR-0054, stage 5c):
// its key owed, its deletion announced.

// replaceFixture is a bucket with versioning off holding one object, and a
// statemachine announcing what a replace deletes.
func replaceFixture(t *testing.T) (versionedFixture, *statemachine.Transitioner, uuid.UUID, string) {
	t.Helper()
	v := seedVersionedFixture(t)
	mustExec(t, v.ctx, v.pool, `UPDATE buckets SET versioning_enabled = false WHERE name = $1`, v.f.bucket)
	sm := statemachine.New(v.pool)
	sm.SetReplacedHook(worker.AnnounceReplacedVersion(worker.NewEventRecorder(zap.NewNop())))
	first := uploadThrough(t, v.ctx, v.h, v.f, []byte("first"))
	key := scanKey(t, v.ctx, v.pool, `SELECT storage_key FROM objects WHERE id = $1`, first.Object.ObjectID)
	return v, sm, first.Object.ObjectID, key
}

// registerReplace signs an upload of body replacing the object at
// versionUploadKey.
func registerReplace(t *testing.T, v versionedFixture, body []byte) *objecth.UploadObjectOutput {
	t.Helper()
	sum := sha256.Sum256(body)
	out, err := v.h.UploadObject(v.ctx, objecth.UploadObjectInput{
		Collection: v.f.collection, Key: versionUploadKey, ContentType: urlKeyContentType,
		SizeBytes: int64(len(body)), ChecksumAlgo: checksum.SHA256,
		ChecksumValue:   base64.StdEncoding.EncodeToString(sum[:]),
		ReplaceExisting: true,
	})
	if err != nil {
		t.Fatalf("UploadObject with replace: %v", err)
	}
	return out
}

// wantReplaced checks that the object reads as body and keeps one version,
// that oldKey is owed and that one deletion by an upload was announced.
func wantReplaced(t *testing.T, v versionedFixture, objectID uuid.UUID, oldKey string, body []byte) {
	t.Helper()
	if got := download(t, v.ctx, v.h, v.f, objectID); !bytes.Equal(got, body) {
		t.Fatalf("the object serves %q, want %q", got, body)
	}
	if rows := objectVersions(t, v.ctx, v.pool, objectID); len(rows) != 1 {
		t.Errorf("versions = %+v, want the replaced one deleted", rows)
	}
	var owed, announced int
	if err := v.pool.QueryRow(v.ctx, `SELECT count(*) FROM pending_purges WHERE storage_key = $1`, oldKey).Scan(&owed); err != nil {
		t.Fatal(err)
	}
	if err := v.pool.QueryRow(v.ctx, `SELECT count(*) FROM event_outbox
		 WHERE event_type = 'paladin.object.version_deleted'
		   AND event_payload->'payload'->>'source' = $1`, worker.VersionDeleteSourceUpload).Scan(&announced); err != nil {
		t.Fatal(err)
	}
	if owed != 1 || announced != 1 {
		t.Errorf("the replaced key owed %d times, its deletion announced %d times; want 1 and 1", owed, announced)
	}
}

func TestAStorageEventFinishesAReplace(t *testing.T) {
	t.Parallel()
	v, sm, objectID, oldKey := replaceFixture(t)
	q := sqlc.New(v.pool)
	ingest := &eventingest.PromoteHandler{
		Lookup: q, Transitioner: sm, Versions: q, VersionPromoter: sm,
		Events: worker.NewEventRecorder(zap.NewNop()), Logger: zap.NewNop(),
	}
	second := []byte("second, by its event")
	next := registerReplace(t, v, second)
	etag := putThrough(t, context.Background(), next, second)
	if err := ingest.Handle(v.ctx, eventingest.CloudEvent{
		ID: uuid.NewV7().String(), Type: eventingest.EventTypeUploaded,
		SubjectFields: eventingest.SubjectFields{
			TenantID: v.f.tenantID.String(), Collection: v.f.collection, Key: versionUploadKey,
			StoragePath: v.versionKey(t, next.VersionID), Bucket: v.f.bucket,
			Etag: etag, SizeBytes: int64(len(second)),
		},
	}); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	wantReplaced(t, v, objectID, oldKey, second)
}

func TestTheReconcilerFinishesAReplace(t *testing.T) {
	t.Parallel()
	v, sm, objectID, oldKey := replaceFixture(t)
	reconciler := worker.NewReconcilerV2(sm,
		adapters.NewReconcilerProbe(sqlc.New(v.pool), v.store.objects),
		worker.ReconcilerV2Config{PendingGraceTTL: time.Second, SettleGrace: time.Second, Events: worker.NewEventRecorder(zap.NewNop())},
		zap.NewNop())
	second := []byte("second, never completed")
	next := registerReplace(t, v, second)
	putThrough(t, v.ctx, next, second)
	v.expirePending(t)
	runTick(t, v.ctx, reconciler)
	wantReplaced(t, v, objectID, oldKey, second)
}

// Versioning turned on between a replacing upload and its completion keeps
// the version it would have replaced: the bucket keeps history now.
func TestAReplaceKeepsTheVersionOnceVersioningIsOn(t *testing.T) {
	t.Parallel()
	v, _, objectID, oldKey := replaceFixture(t)
	second := []byte("second, after versioning was turned on")
	next := registerReplace(t, v, second)
	putThrough(t, v.ctx, next, second)
	mustExec(t, v.ctx, v.pool, `UPDATE buckets SET versioning_enabled = true WHERE name = $1`, v.f.bucket)
	if _, err := v.h.CompleteObject(v.ctx, objecth.CompleteObjectInput{
		Collection: v.f.collection, ObjectID: objectID.String(), VersionID: next.VersionID.String(),
	}); err != nil {
		t.Fatalf("CompleteObject: %v", err)
	}
	if got := download(t, v.ctx, v.h, v.f, objectID); !bytes.Equal(got, second) {
		t.Fatalf("the object serves %q, want %q", got, second)
	}
	if rows := objectVersions(t, v.ctx, v.pool, objectID); len(rows) != 2 {
		t.Errorf("versions = %+v, want the older one kept", rows)
	}
	var owed int
	if err := v.pool.QueryRow(v.ctx, `SELECT count(*) FROM pending_purges WHERE storage_key = $1`, oldKey).Scan(&owed); err != nil {
		t.Fatal(err)
	}
	if owed != 0 {
		t.Errorf("the kept version's key owed %d times, want none", owed)
	}
}
