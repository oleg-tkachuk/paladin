//go:build integration

package components

import (
	"context"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	"github.com/oleg-tkachuk/paladin/backend/internal/sharelink"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
	"github.com/oleg-tkachuk/paladin/backend/internal/storage/storagepath"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
)

// versionedDoc is the key the version tests migrate.
const versionedDoc = "doc.txt"

// olderVersion is an AVAILABLE older version of an object: its id and the
// key of its own bytes.
type olderVersion struct {
	id  uuid.UUID
	key string
}

// addOlderVersion records an older version of objectID with bytes of its own
// in bucket, as a promote leaves the version it replaced (ADR-0054).
func (f publicMigrationFixture) addOlderVersion(t *testing.T, ctx context.Context, objectID uuid.UUID, bucket string) olderVersion {
	t.Helper()
	id := uuid.NewV7()
	path, err := storagepath.RowPath(f.tenant, id, versionedDoc)
	if err != nil {
		t.Fatal(err)
	}
	loc := f.loc(bucket, "docs", versionedDoc)
	loc.Path = path
	f.store.put(loc, lateSize)
	etag, err := f.store.ObjectETag(ctx, loc)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, ctx, f.pool, `INSERT INTO object_versions (id, tenant_id, object_id, is_delete_marker, state, size_bytes, etag, storage_key, created_at)
		VALUES ($1, $2, $3, false, 'AVAILABLE', $4, $5, $6, now() - interval '1 hour')`,
		id, f.tenant, objectID, lateSize, etag, path.String())
	return olderVersion{id: id, key: path.String()}
}

// versionLoc is where in bucket the version's bytes are.
func (f publicMigrationFixture) versionLoc(t *testing.T, bucket string, v olderVersion) worker.CopyLocation {
	t.Helper()
	path, err := storagepath.StoredPath(f.tenant, v.key)
	if err != nil {
		t.Fatal(err)
	}
	loc := f.loc(bucket, "docs", versionedDoc)
	loc.Path = path
	return loc
}

// seedVersionedMigration is a tenant with one private object that has an
// older version with bytes and a delete marker, ready to migrate.
func seedVersionedMigration(t *testing.T, ctx context.Context) (publicMigrationFixture, uuid.UUID, olderVersion) {
	t.Helper()
	f := seedPublicMigrationFixture(t, ctx)
	f.addCollection(t, ctx, "docs", f.private, false)
	f.upload(t, ctx, "docs", versionedDoc, lateSize)
	objectID := f.objectID(t, ctx, "docs", versionedDoc)
	older := f.addOlderVersion(t, ctx, objectID, f.private)
	mustExec(t, ctx, f.pool, `INSERT INTO object_versions (tenant_id, object_id, is_delete_marker, state)
		VALUES ($1, $2, true, 'AVAILABLE')`, f.tenant, objectID)
	return f, objectID, older
}

// A migration moves an object's older versions with it: their bytes reach
// the target, each records the target's ETag, and the cleanup deletes their
// source copies with the object's (ADR-0054).
func TestStorageMigrationMovesEveryVersion(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f, objectID, older := seedVersionedMigration(t, ctx)

	f.enterMoving(t, ctx)
	f.tickUntil(t, ctx, f.moveWorker(time.Now), worker.MigStateCompleted)
	if r := f.row(t, ctx, objectID); r.placed != f.dedicated {
		t.Fatalf("object placed in %s, want the target", r.placed)
	}
	target := f.versionLoc(t, f.dedicated, older)
	if !f.store.has(target) {
		t.Fatal("the older version's bytes are not in the target")
	}
	wantETag, err := f.store.ObjectETag(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	var etag string
	if err := f.pool.QueryRow(ctx, `SELECT etag FROM object_versions WHERE id = $1`, older.id).Scan(&etag); err != nil {
		t.Fatal(err)
	}
	if etag != wantETag {
		t.Errorf("the version records ETag %q, want the target's %q", etag, wantETag)
	}

	later := func() time.Time { return time.Now().Add(2 * movesURLWindow) }
	f.tickUntil(t, ctx, f.moveWorker(later), worker.MigStateCleaned)
	if f.store.has(f.versionLoc(t, f.private, older)) {
		t.Error("the older version's source copy survived the cleanup")
	}
	if !f.store.has(target) {
		t.Error("the cleanup deleted the older version's target copy")
	}
}

// A migration to another bucket keeps the object's share links serving: the
// one on the object and the one pinning an older version.
func TestStorageMigrationKeepsShareLinksActive(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f, objectID, older := seedVersionedMigration(t, ctx)
	var collection uuid.UUID
	var writtenAt *time.Time
	if err := f.pool.QueryRow(ctx, `SELECT collection_id, bytes_written_at FROM objects WHERE id = $1`, objectID).
		Scan(&collection, &writtenAt); err != nil {
		t.Fatal(err)
	}
	links := map[string]uuid.UUID{
		"on the object":        insertShareLink(t, ctx, f.pool, f.tenant, collection, objectID, uuid.Nil(), writtenAt),
		"on the older version": insertShareLink(t, ctx, f.pool, f.tenant, collection, objectID, older.id, writtenAt),
	}

	f.enterMoving(t, ctx)
	f.tickUntil(t, ctx, f.moveWorker(time.Now), worker.MigStateCompleted)
	if r := f.row(t, ctx, objectID); r.placed != f.dedicated {
		t.Fatalf("object placed in %s, want the target", r.placed)
	}
	repo := adapters.NewShareLinkRepo(sqlc.New(f.pool), f.pool)
	for name, id := range links {
		l, err := repo.GetLink(ctx, id)
		if err != nil {
			t.Fatalf("read the link %s: %v", name, err)
		}
		if got := l.StateAt(time.Now()); got != sharelink.StateActive {
			t.Errorf("the link %s is %s after the move, want active", name, got)
		}
		obj, found, err := repo.PinnedObject(ctx, l.ObjectID, l.VersionID)
		if err != nil || !found {
			t.Fatalf("read what the link %s serves: found %v, %v", name, found, err)
		}
		if !l.Serves(obj) {
			t.Errorf("the link %s serves nothing after the move", name)
		}
	}
}

// A rollback moves the versions back into the source.
func TestStorageMigrationRollbackMovesVersionsBack(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f, objectID, older := seedVersionedMigration(t, ctx)
	// An upload still pending in the source keeps the migration moving.
	f.registerUpload(t, ctx, lateKey, f.private)
	f.enterMoving(t, ctx)
	w := f.moveWorker(time.Now)
	f.tick(t, ctx, w)
	if r := f.row(t, ctx, objectID); r.placed != f.dedicated {
		t.Fatalf("object placed in %s before the rollback, want the target", r.placed)
	}
	f.store.mu.Lock()
	delete(f.store.objects, storeKey(f.versionLoc(t, f.private, older)))
	f.store.mu.Unlock()

	mustExec(t, ctx, f.pool, `UPDATE buckets SET provision_state = 'deleting' WHERE name = $1`, f.dedicated)
	f.tick(t, ctx, w)
	mustExec(t, ctx, f.pool, `UPDATE buckets SET provision_state = 'ready' WHERE name = $1`, f.dedicated)
	f.tick(t, ctx, w)
	f.expireURLs(t, ctx)
	f.tickUntil(t, ctx, w, worker.MigStateFailed)
	if r := f.row(t, ctx, objectID); r.placed != f.private {
		t.Fatalf("object placed in %s after the rollback, want the source", r.placed)
	}
	if !f.store.has(f.versionLoc(t, f.private, older)) {
		t.Error("the rollback left the older version's bytes in the target")
	}
}

// An object waits while a version of it is PENDING in the bucket being
// emptied: the version's promote places the object in its bucket, which
// would leave the older versions in the other one.
func TestStorageMigrationWaitsForAPendingVersion(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f, objectID, _ := seedVersionedMigration(t, ctx)
	mustExec(t, ctx, f.pool, `INSERT INTO object_versions (tenant_id, object_id, is_delete_marker, state, size_bytes, storage_key, presign_expires_at, upload_bucket_id)
		SELECT $1, $2, false, 'PENDING', 1, $3, now() + interval '1 hour', b.id FROM buckets b WHERE b.name = $4`,
		f.tenant, objectID, f.tenant.String()+"/_"+uuid.NewV7().String()+"/"+versionedDoc, f.private)

	f.enterMoving(t, ctx)
	w := f.moveWorker(time.Now)
	for range maxMoveTicks / 2 {
		f.tick(t, ctx, w)
	}
	if r := f.row(t, ctx, objectID); r.placed != f.private {
		t.Fatalf("object placed in %s with a version PENDING in the source, want it left there", r.placed)
	}
	if state := f.migrationState(t, ctx); state != worker.MigStateMoving {
		t.Fatalf("migration %s with a version anchored in the source, want moving", state)
	}
	mustExec(t, ctx, f.pool, `DELETE FROM object_versions WHERE object_id = $1 AND state = 'PENDING'`, objectID)
	f.tickUntil(t, ctx, w, worker.MigStateCompleted)
	if r := f.row(t, ctx, objectID); r.placed != f.dedicated {
		t.Fatalf("object placed in %s once its version settled, want the target", r.placed)
	}
}

// The delete of one version while the tenant migrates owes its copy in the
// migration's other bucket, as the object's own delete does; a permanent
// delete owes every version's copy there too.
func TestStorageMigrationPurgeOwesEveryVersionsCopy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f, objectID, older := seedVersionedMigration(t, ctx)
	second := f.addOlderVersion(t, ctx, objectID, f.private)
	f.enterMoving(t, ctx)
	f.tick(t, ctx, f.moveWorker(time.Now))
	if r := f.row(t, ctx, objectID); r.placed != f.dedicated {
		t.Fatalf("object placed in %s, want the target", r.placed)
	}

	q := sqlc.New(f.pool)
	objects := adapters.NewObjectRepo(q, f.pool)
	sm := statemachine.New(f.pool)
	rv := f.version(t, ctx, objectID)
	if _, err := sm.DeleteVersionInTx(ctx, objectID, older.id, rv, false, nil,
		func(ctx context.Context, tx pgx.Tx, _ statemachine.VersionDeletion) error {
			return objects.OweMigrationCopiesTx(ctx, tx, f.tenant, objectID)
		}); err != nil {
		t.Fatalf("DeleteVersionInTx: %v", err)
	}
	if got := f.debtBuckets(t, ctx, older.key); !sameSet(got, []string{f.dedicated, f.private}) {
		t.Errorf("the deleted version's key is owed in %v, want both buckets", got)
	}

	rv = f.version(t, ctx, objectID)
	if err := objects.RunInTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if err := objects.HardDeleteTx(ctx, tx, f.tenant, objectID, rv); err != nil {
			return err
		}
		return objects.EnqueuePurgeTx(ctx, tx, objecth.PurgeDebt{
			PurgeID: uuid.New(), TenantID: f.tenant, ObjectID: objectID,
			BackendID: f.backend, BucketName: f.dedicated, Collection: "docs", Key: versionedDoc,
			StorageKey: f.storageKey(t, ctx, objectID),
		})
	}); err != nil {
		t.Fatalf("permanent delete: %v", err)
	}
	if got := f.debtBuckets(t, ctx, second.key); !sameSet(got, []string{f.dedicated, f.private}) {
		t.Errorf("the remaining version's key is owed in %v, want both buckets", got)
	}
}

// debtBuckets is the buckets pending_purges owes storageKey in.
func (f publicMigrationFixture) debtBuckets(t *testing.T, ctx context.Context, storageKey string) []string {
	t.Helper()
	rows, err := f.pool.Query(ctx, `SELECT b.name FROM pending_purges p JOIN buckets b ON b.id = p.bucket_id
		WHERE p.storage_key = $1 ORDER BY b.name`, storageKey)
	if err != nil {
		t.Fatal(err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return names
}

// storageKey is the key the object reads as.
func (f publicMigrationFixture) storageKey(t *testing.T, ctx context.Context, objectID uuid.UUID) string {
	t.Helper()
	return scanKey(t, ctx, f.pool, `SELECT storage_key FROM objects WHERE id = $1`, objectID)
}

func sameSet(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	seen := map[string]int{}
	for _, g := range got {
		seen[g]++
	}
	for _, w := range want {
		if seen[w] == 0 {
			return false
		}
		seen[w]--
	}
	return true
}
