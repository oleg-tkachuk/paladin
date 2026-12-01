//go:build integration

package components

import (
	"context"
	"errors"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/oleg-tkachuk/paladin/backend/internal/storage/storagepath"
)

// beforeStorageKey is the last migration under which an object row recorded
// no storage key (ADR-0052).
const beforeStorageKey = 141

// storageKeyWrittenOnce is the constraint name migration 142 raises when a
// row's storage key is changed.
const storageKeyWrittenOnce = "objects_storage_key_written_once"

// storageKeyUnique is the unique index on objects.storage_key.
const storageKeyUnique = "objects_storage_key_key"

// SQLSTATEs the tests expect.
const sqlStateUniqueViolation = "23505"

// nestedCollection is a collection name holding "/", whose storage path joins
// its segments with storagepath.CollectionSegmentSeparator.
func nestedCollection(hex string) string { return "nest-" + hex + "/inner-" + hex }

// addCollection binds another collection of the fixture's tenant to its
// bucket and returns its id.
func addCollection(t *testing.T, ctx context.Context, pool *pgxpool.Pool, f fixture, name string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO collections (tenant_id, name, bucket_id)
		SELECT $1, $2, bucket_id FROM collections WHERE id = $3 RETURNING id`,
		f.tenantID, name, f.collectionID).Scan(&id); err != nil {
		t.Fatalf("add collection %s: %v", name, err)
	}
	return id
}

// insertObject inserts an AVAILABLE row placed in its collection's bucket,
// with the storage key given, or none when key is "" (a schema before 142).
func insertObject(t *testing.T, ctx context.Context, pool *pgxpool.Pool, tenant, collection uuid.UUID, path, key string) uuid.UUID {
	t.Helper()
	id := uuid.NewV7()
	columns, values := "", ""
	args := []any{id, tenant, collection, path}
	if key != "" {
		columns, values = ", storage_key", ", $5"
		args = append(args, key)
	}
	mustExec(t, ctx, pool, `INSERT INTO objects (id, tenant_id, collection_id, path, state, content_type,
			placement_bucket_id`+columns+`)
		SELECT $1, $2, c.id, $4, 'AVAILABLE', 'text/plain', c.bucket_id`+values+`
		  FROM collections c WHERE c.id = $3`, args...)
	return id
}

// insertSession inserts a multipart session for an object, writing its
// object's key, or none under a schema that has no column for it (legacy).
func insertSession(t *testing.T, ctx context.Context, pool *pgxpool.Pool, f fixture, object uuid.UUID, collection, path string, legacy bool) string {
	t.Helper()
	upload := "upload-" + uuid.New().String()[:8]
	columns, values := ", storage_key", ", (SELECT storage_key FROM objects WHERE id = $2)"
	if legacy {
		columns, values = "", ""
	}
	mustExec(t, ctx, pool, `INSERT INTO multipart_uploads (tenant_id, object_id, bucket_id, storage_upload_id,
			part_size_bytes, total_parts, initiated_by_subject, initiated_by_kind, collection_name, path`+columns+`)
		SELECT $1, $2, c.bucket_id, $3, 5242880, 2, 'tester', 'user', $4, $5`+values+`
		  FROM collections c WHERE c.id = $6`, f.tenantID, object, upload, collection, path, f.collectionID)
	return upload
}

// scanKey reads one storage_key.
func scanKey(t *testing.T, ctx context.Context, pool *pgxpool.Pool, query string, args ...any) string {
	t.Helper()
	var key string
	if err := pool.QueryRow(ctx, query, args...).Scan(&key); err != nil {
		t.Fatalf("read storage key: %v", err)
	}
	return key
}

// compose is storagepath.Compose, failing the test on an error.
func compose(t *testing.T, tenant uuid.UUID, collection, key string) string {
	t.Helper()
	path, err := storagepath.Compose(tenant, collection, key)
	if err != nil {
		t.Fatalf("compose %s/%s: %v", collection, key, err)
	}
	return path
}

// The migration records every existing row's key as storagepath.Compose
// builds it — a nested collection included — on objects, multipart sessions
// and both debts, without moving a resource_version.
func TestStorageKeyMigrationBackfills(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgresAt(t, beforeStorageKey)
	db := stdlib.OpenDBFromPool(pool)
	t.Cleanup(func() { _ = db.Close() })
	f := seedFixture(t, ctx, pool)
	nested := nestedCollection(uuid.New().String()[:8])
	nestedID := addCollection(t, ctx, pool, f, nested)

	flat := insertObject(t, ctx, pool, f.tenantID, f.collectionID, "flat/a.txt", "")
	deep := insertObject(t, ctx, pool, f.tenantID, nestedID, "deep/b.txt", "")
	upload := insertSession(t, ctx, pool, f, deep, nested, "deep/b.txt", true)
	mustExec(t, ctx, pool, `INSERT INTO pending_purges (tenant_id, object_id, bucket_id, collection_name, path)
		SELECT $1, $2, bucket_id, $3, 'gone/c.txt' FROM collections WHERE id = $4`,
		f.tenantID, uuid.NewV7(), nested, nestedID)
	mustExec(t, ctx, pool, `INSERT INTO pending_multipart_aborts (tenant_id, object_id, bucket_id,
			collection_name, path, storage_upload_id)
		SELECT $1, $2, bucket_id, $3, 'gone/d.bin', 'aborted-upload' FROM collections WHERE id = $4`,
		f.tenantID, uuid.NewV7(), nested, nestedID)
	versions := map[uuid.UUID]int64{}
	for _, id := range []uuid.UUID{flat, deep} {
		var v int64
		if err := pool.QueryRow(ctx, `SELECT resource_version FROM objects WHERE id = $1`, id).Scan(&v); err != nil {
			t.Fatalf("read version: %v", err)
		}
		versions[id] = v
	}

	if err := goose.Up(db, "."); err != nil {
		t.Fatalf("migrate up: %v", err)
	}

	for _, tc := range []struct {
		name, got, want string
	}{
		{"object in a flat collection", scanKey(t, ctx, pool, `SELECT storage_key FROM objects WHERE id = $1`, flat),
			compose(t, f.tenantID, f.collection, "flat/a.txt")},
		{"object in a nested collection", scanKey(t, ctx, pool, `SELECT storage_key FROM objects WHERE id = $1`, deep),
			compose(t, f.tenantID, nested, "deep/b.txt")},
		{"multipart session", scanKey(t, ctx, pool, `SELECT storage_key FROM multipart_uploads WHERE storage_upload_id = $1`, upload),
			compose(t, f.tenantID, nested, "deep/b.txt")},
		{"purge debt", scanKey(t, ctx, pool, `SELECT storage_key FROM pending_purges WHERE path = 'gone/c.txt'`),
			compose(t, f.tenantID, nested, "gone/c.txt")},
		{"multipart abort debt", scanKey(t, ctx, pool, `SELECT storage_key FROM pending_multipart_aborts WHERE storage_upload_id = 'aborted-upload'`),
			compose(t, f.tenantID, nested, "gone/d.bin")},
	} {
		if tc.got != tc.want {
			t.Errorf("%s: storage_key %q, want %q", tc.name, tc.got, tc.want)
		}
	}
	for id, before := range versions {
		var v int64
		if err := pool.QueryRow(ctx, `SELECT resource_version FROM objects WHERE id = $1`, id).Scan(&v); err != nil {
			t.Fatalf("read version: %v", err)
		}
		if v != before {
			t.Errorf("object %s: resource_version %d → %d; the backfill is bookkeeping", id, before, v)
		}
	}
}

// sqlStateNotNullViolation is the SQLSTATE of a NULL in a NOT NULL column.
const sqlStateNotNullViolation = "23502"

// pgNotNull fails the test unless err is a NOT NULL violation on column.
func pgNotNull(t *testing.T, err error, column string) {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != sqlStateNotNullViolation || pgErr.ColumnName != column {
		t.Fatalf("err = %v, want %s on %s", err, sqlStateNotNullViolation, column)
	}
}

// pgError fails the test unless err is a Postgres error with the code and
// constraint given.
func pgError(t *testing.T, err error, code, constraint string) {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != code || pgErr.ConstraintName != constraint {
		t.Fatalf("err = %v, want %s on %s", err, code, constraint)
	}
}

// A row inserted without a key is refused: every writer records it (ADR-0052,
// stage 4). One inserted with a key keeps it, no update changes it, and two
// rows never share one.
func TestObjectStorageKeyIsWrittenOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)
	nested := nestedCollection(uuid.New().String()[:8])
	nestedID := addCollection(t, ctx, pool, f, nested)

	_, err := pool.Exec(ctx, `INSERT INTO objects (tenant_id, collection_id, path, state, content_type, placement_bucket_id)
		SELECT $1, c.id, 'unkeyed.txt', 'AVAILABLE', 'text/plain', c.bucket_id FROM collections c WHERE c.id = $2`,
		f.tenantID, nestedID)
	pgNotNull(t, err, "storage_key")
	own := f.tenantID.String() + "/_" + uuid.NewV7().String() + "/own.txt"
	kept := insertObject(t, ctx, pool, f.tenantID, f.collectionID, "own.txt", own)
	if got := scanKey(t, ctx, pool, `SELECT storage_key FROM objects WHERE id = $1`, kept); got != own {
		t.Errorf("a row inserted with a key: %q, want %q", got, own)
	}

	_, err = pool.Exec(ctx, `UPDATE objects SET storage_key = storage_key || '-moved' WHERE id = $1`, kept)
	pgError(t, err, sqlStateCheckViolation, storageKeyWrittenOnce)
	if _, err := pool.Exec(ctx, `UPDATE objects SET content_type = 'text/csv' WHERE id = $1`, kept); err != nil {
		t.Errorf("an update leaving the key alone was refused: %v", err)
	}

	_, err = pool.Exec(ctx, `INSERT INTO objects (tenant_id, collection_id, path, state, content_type,
			placement_bucket_id, storage_key)
		SELECT $1, c.id, 'other.txt', 'AVAILABLE', 'text/plain', c.bucket_id, $2
		  FROM collections c WHERE c.id = $3`, f.tenantID, own, f.collectionID)
	pgError(t, err, sqlStateUniqueViolation, storageKeyUnique)
}

// What outlives a row carries the row's own key, not one recomputed from its
// path: the debt a deleted object's upload URL leaves, a multipart session and
// the abort its cascade owes. A debt written without a key is refused.
func TestStorageKeyDebtsCarryTheRowsKey(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)
	own := f.tenantID.String() + "/_" + uuid.NewV7().String() + "/owed.bin"
	id := uuid.NewV7()
	mustExec(t, ctx, pool, `INSERT INTO objects (id, tenant_id, collection_id, path, state, content_type,
			upload_bucket_id, presign_expires_at, storage_key)
		SELECT $1, $2, c.id, 'owed.bin', 'PENDING', 'application/octet-stream', c.bucket_id, $3, $4
		  FROM collections c WHERE c.id = $5`,
		id, f.tenantID, time.Now().Add(time.Hour), own, f.collectionID)
	upload := insertSession(t, ctx, pool, f, id, f.collection, "owed.bin", false)
	if got := scanKey(t, ctx, pool, `SELECT storage_key FROM multipart_uploads WHERE storage_upload_id = $1`, upload); got != own {
		t.Errorf("multipart session: %q, want its object's %q", got, own)
	}

	mustExec(t, ctx, pool, `DELETE FROM objects WHERE id = $1`, id)
	if got := scanKey(t, ctx, pool, `SELECT storage_key FROM pending_purges WHERE object_id = $1`, id); got != own {
		t.Errorf("upload-URL debt: %q, want the row's %q", got, own)
	}
	if got := scanKey(t, ctx, pool, `SELECT storage_key FROM pending_multipart_aborts WHERE storage_upload_id = $1`, upload); got != own {
		t.Errorf("abort debt: %q, want the session's %q", got, own)
	}

	_, err := pool.Exec(ctx, `INSERT INTO pending_purges (tenant_id, object_id, bucket_id, collection_name, path)
		SELECT $1, $2, bucket_id, $3, 'legacy.txt' FROM collections WHERE id = $4`,
		f.tenantID, uuid.NewV7(), f.collection, f.collectionID)
	pgNotNull(t, err, "storage_key")
}

// Down from 142 drops the key and restores the debt triggers, and up again
// records it.
func TestStorageKeyMigrationRoundTrips(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	db := stdlib.OpenDBFromPool(pool)
	t.Cleanup(func() { _ = db.Close() })
	f := seedFixture(t, ctx, pool)
	id := insertObject(t, ctx, pool, f.tenantID, f.collectionID, "round.txt", compose(t, f.tenantID, f.collection, "round.txt"))

	if err := goose.DownTo(db, ".", beforeStorageKey); err != nil {
		t.Fatalf("migrate down to %d: %v", beforeStorageKey, err)
	}
	var present bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.columns
		WHERE table_name = 'objects' AND column_name = 'storage_key')`).Scan(&present); err != nil {
		t.Fatalf("read columns: %v", err)
	}
	if present {
		t.Fatal("down left objects.storage_key")
	}
	mustExec(t, ctx, pool, `UPDATE objects SET upload_bucket_id = placement_bucket_id,
		presign_expires_at = now() + interval '1 hour' WHERE id = $1`, id)
	mustExec(t, ctx, pool, `DELETE FROM objects WHERE id = $1`, id)
	var debts int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pending_purges WHERE object_id = $1`, id).Scan(&debts); err != nil {
		t.Fatalf("count debts: %v", err)
	}
	if debts != 1 {
		t.Fatalf("down: %d upload-URL debts for a deleted anchored row, want 1", debts)
	}

	if err := goose.Up(db, "."); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	if got, want := scanKey(t, ctx, pool, `SELECT storage_key FROM pending_purges WHERE object_id = $1`, id),
		compose(t, f.tenantID, f.collection, "round.txt"); got != want {
		t.Errorf("up: debt key %q, want %q", got, want)
	}
}
