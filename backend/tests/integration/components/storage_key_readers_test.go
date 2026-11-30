//go:build integration

package components

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	"github.com/oleg-tkachuk/paladin/backend/internal/storage/storagepath"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
	"github.com/oleg-tkachuk/paladin/backend/tests/objectrow"
)

// ownKey is a path in a row's own layout, "<tenant>/_<object id>/<key>":
// no composition of a collection and a key gives it, so a reader that reaches
// the store at it read it from the row (ADR-0052).
func ownKey(tenantID, objectID uuid.UUID, key string) string {
	return tenantID.String() + "/_" + objectID.String() + "/" + key
}

// pathRecorder is a store that records the path of every call.
type pathRecorder struct {
	mu    sync.Mutex
	paths []string
}

func (r *pathRecorder) record(p storagepath.Path) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.paths = append(r.paths, p.String())
}

func (r *pathRecorder) reached(path string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Contains(r.paths, path)
}

func (r *pathRecorder) Head(_ context.Context, _, _ string, p storagepath.Path, _ string) (string, int64, string, string, error) {
	r.record(p)
	return "etag", 0, "", "", nil
}

func (r *pathRecorder) DeleteObject(_ context.Context, _, _ string, p storagepath.Path) error {
	r.record(p)
	return nil
}

func (r *pathRecorder) AbortMultipart(_ context.Context, _, _ string, p storagepath.Path, _ string) error {
	r.record(p)
	return nil
}

// seedOwnKeyObject seeds an object of f in state whose row records a path of
// its own layout, and returns its id and that path.
func seedOwnKeyObject(t *testing.T, ctx context.Context, f fixture, pool *pgxpool.Pool, state, key string) (uuid.UUID, string) {
	t.Helper()
	id := uuid.NewV7()
	own := ownKey(f.tenantID, id, key)
	seedObject(t, ctx, pool, objectrow.Row{
		ID: id, TenantID: f.tenantID, Collection: f.collection, Path: key, State: state, StorageKey: own,
	})
	return id, own
}

// Every read of an object row carries the path the row records.
func TestObjectReadsCarryTheRecordedKey(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)
	id, own := seedOwnKeyObject(t, ctx, f, pool, objectrow.StateAvailable, "a.pdf")
	q := sqlc.New(pool)

	obj, err := adapters.NewObjectRepo(q, pool).FindByName(ctx, f.tenantID, f.collection, id.String())
	if err != nil || obj.StorageKey != own {
		t.Errorf("FindByName = %q, %v; want %q", obj.StorageKey, err, own)
	}
	ref, err := adapters.NewPresignRepo(q, pool).LookupObject(ctx, f.tenantID, f.collection, id)
	if err != nil || ref.StorageKey != own {
		t.Errorf("LookupObject = %q, %v; want %q", ref.StorageKey, err, own)
	}
	repo := adapters.NewObjectRepo(q, pool)
	byPath, err := repo.FindByPath(ctx, f.tenantID, f.collection, "a.pdf")
	if err != nil || byPath.StorageKey != own {
		t.Errorf("FindByPath = %q, %v; want %q", byPath.StorageKey, err, own)
	}
	byIDs, err := repo.FindByIDs(ctx, f.tenantID, []uuid.UUID{id})
	if err != nil || len(byIDs) != 1 || byIDs[0].StorageKey != own {
		t.Errorf("FindByIDs = %+v, %v; want %q", byIDs, err, own)
	}
	newPath := pathOf(f.tenantID, f.collection, "new.bin")
	created, err := repo.CreateObject(ctx, objecth.CreateObjectArgs{ObjectID: uuid.NewV7(),
		TenantID: f.tenantID, Collection: f.collection, Key: "new.bin", Path: newPath,
		ContentType: "application/octet-stream", PresignExpiresAt: time.Now().Add(time.Hour),
		UploadBackendID: f.backend, UploadBucket: f.bucket,
	})
	if err != nil || created.StorageKey != newPath.String() {
		t.Errorf("CreateObject = %q, %v; want %q", created.StorageKey, err, newPath)
	}
	replicas, err := adapters.NewReplicaRepo(q).ReplicaObjects(ctx, []uuid.UUID{id})
	if err != nil || replicas[id].StorageKey != own {
		t.Errorf("ReplicaObjects = %q, %v; want %q", replicas[id].StorageKey, err, own)
	}
}

// The reconciler HEADs, and deletes, the bytes at the path the row records.
func TestReconcilerProbeUsesTheRecordedKey(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)
	id, own := seedOwnKeyObject(t, ctx, f, pool, objectrow.StatePending, "a.bin")
	store := &pathRecorder{}
	probe := adapters.NewReconcilerProbe(sqlc.New(pool), store)

	if _, _, _, _, _, _, err := probe.HeadByObjectID(ctx, id); err != nil {
		t.Fatalf("HeadByObjectID: %v", err)
	}
	if !store.reached(own) {
		t.Errorf("HEAD reached %v, want %s", store.paths, own)
	}
	store.paths = nil
	if err := probe.DeleteByObjectID(ctx, id); err != nil {
		t.Fatalf("DeleteByObjectID: %v", err)
	}
	if !store.reached(own) {
		t.Errorf("DELETE reached %v, want %s", store.paths, own)
	}
}

// A purge debt deletes the bytes at the path it names, not at one composed
// from its collection and key.
func TestPurgeDrainerDeletesTheDebtsKey(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)
	own := ownKey(f.tenantID, uuid.New(), "k-orphan")
	id := seedPurgeDebtAt(t, ctx, pool, f, "k-orphan")
	mustExec(t, ctx, pool, `UPDATE pending_purges SET storage_key = $2 WHERE id = $1`, id, own)

	store := &pathRecorder{}
	d := &worker.PurgeDrainer{
		Pool: pool, Q: sqlc.New(pool), Storage: store,
		BatchSize: 10, MaxBackoff: time.Hour, Logger: zap.NewNop(),
	}
	if err := d.Sweep(ctx); err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if !store.reached(own) || purgeRowCount(t, ctx, pool, id) != 0 {
		t.Errorf("deleted %v, debt rows %d; want %s deleted and the debt settled",
			store.paths, purgeRowCount(t, ctx, pool, id), own)
	}
}

// A multipart session takes its object's recorded path, and both its reaper
// and its abort debt abort the upload there.
func TestMultipartSessionsUseTheRecordedKey(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	s := seedMultipartOwnKey(t, ctx, pool, staleAge)

	sess, err := adapters.NewMultipartRepo(sqlc.New(pool), pool).GetSession(ctx, s.upload.String())
	if err != nil || sess.Path.String() != s.own {
		t.Fatalf("GetSession = %q, %v; want %q", sess.Path, err, s.own)
	}

	store := &pathRecorder{}
	if err := newReaper(pool, store).Sweep(ctx); err != nil {
		t.Fatalf("reaper: %v", err)
	}
	if !store.reached(s.own) {
		t.Errorf("the reaper aborted at %v, want %s", store.paths, s.own)
	}

	debt := seedMultipartOwnKey(t, ctx, pool, freshAge)
	mustExec(t, ctx, pool, `DELETE FROM objects WHERE id = $1`, debt.object)
	var recorded string
	if err := pool.QueryRow(ctx, `SELECT storage_key FROM pending_multipart_aborts WHERE storage_upload_id = $1`,
		debt.storageID).Scan(&recorded); err != nil || recorded != debt.own {
		t.Fatalf("abort debt records %q, %v; want %q", recorded, err, debt.own)
	}
	if err := newAbortDrainer(pool, store).Sweep(ctx); err != nil {
		t.Fatalf("abort drainer: %v", err)
	}
	if !store.reached(debt.own) {
		t.Errorf("the abort drainer aborted at %v, want %s", store.paths, debt.own)
	}
}

// ownKeySession is a multipart session whose object records a path of its
// own layout.
type ownKeySession struct {
	multipartSeed
	own string
}

// seedMultipartOwnKey is seedMultipart for an object whose row records a path
// of its own layout, which the session takes.
func seedMultipartOwnKey(t *testing.T, ctx context.Context, pool *pgxpool.Pool, age time.Duration) ownKeySession {
	t.Helper()
	s := seedMultipart(t, ctx, pool, age)
	own := ownKey(s.tenant, s.object, s.path)
	// The seed's session copied the object's key at insert; both move to the
	// row's own layout, as a row created so records it.
	mustExec(t, ctx, pool, `ALTER TABLE objects DISABLE TRIGGER objects_keep_storage_key`)
	mustExec(t, ctx, pool, `UPDATE objects SET storage_key = $2 WHERE id = $1`, s.object, own)
	mustExec(t, ctx, pool, `ALTER TABLE objects ENABLE TRIGGER objects_keep_storage_key`)
	mustExec(t, ctx, pool, `UPDATE multipart_uploads SET storage_key = $2 WHERE id = $1`, s.upload, own)
	return ownKeySession{multipartSeed: s, own: own}
}

// A storage migration moves, and cleans up, the bytes at the path the row
// records.
func TestStorageMigrationListsTheRecordedKey(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)
	id, own := seedOwnKeyObject(t, ctx, f, pool, objectrow.StateAvailable, "m.bin")
	var bucketID uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT bucket_id FROM collections WHERE id = $1`, f.collectionID).Scan(&bucketID); err != nil {
		t.Fatal(err)
	}
	repo := adapters.NewStorageMigrationRepo(sqlc.New(pool), pool)
	at := worker.MigrationRead{TenantID: f.tenantID}
	bucket := worker.MigrationBucket{ID: bucketID, BackendID: f.backend, Bucket: f.bucket}

	movable, err := repo.ListMovable(ctx, at, bucket, uuid.Nil(), 10)
	if err != nil || len(movable) != 1 || movable[0].ID != id || movable[0].StorageKey != own {
		t.Errorf("ListMovable = %+v, %v; want %s at %s", movable, err, id, own)
	}
	cleanable, err := repo.ListCleanable(ctx, at, bucket, "", "", 10)
	if err != nil || len(cleanable) != 1 || cleanable[0].StorageKey != own {
		t.Errorf("ListCleanable = %+v, %v; want %s", cleanable, err, own)
	}
}
