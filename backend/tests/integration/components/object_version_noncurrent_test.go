//go:build integration

package components

import (
	"context"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/oleg-tkachuk/paladin/backend/tests/objectrow"
)

// noncurrentDates is when each of the object's AVAILABLE versions stopped
// being current, by version; a current version is absent.
func (v versionedFixture) noncurrentDates(t *testing.T, objectID uuid.UUID) map[uuid.UUID]time.Time {
	t.Helper()
	rows, err := v.pool.Query(v.ctx, `SELECT id, noncurrent_since FROM object_versions
		WHERE object_id = $1 AND state = 'AVAILABLE'`, objectID)
	if err != nil {
		t.Fatalf("read noncurrent dates: %v", err)
	}
	defer rows.Close()
	out := map[uuid.UUID]time.Time{}
	for rows.Next() {
		var id uuid.UUID
		var since *time.Time
		if err := rows.Scan(&id, &since); err != nil {
			t.Fatalf("scan noncurrent date: %v", err)
		}
		if since != nil {
			out[id] = *since
		}
	}
	return out
}

// assertOnlyCurrent fails unless every AVAILABLE version of the object but
// current carries a date and current carries none.
func (v versionedFixture) assertOnlyCurrent(t *testing.T, objectID, current uuid.UUID, versions int) {
	t.Helper()
	dates := v.noncurrentDates(t, objectID)
	if _, dated := dates[current]; dated {
		t.Errorf("the current version %s is dated noncurrent", current)
	}
	if len(dates) != versions-1 {
		t.Errorf("%d versions dated noncurrent, want %d: %v", len(dates), versions-1, dates)
	}
}

// Every move to another version dates the one left and clears the one
// reached: an overwrite, a restore of a version and the delete of the current
// one (ADR-0054, stage 4c).
func TestAVersionIsDatedWhenItStopsBeingCurrent(t *testing.T) {
	t.Parallel()
	v := seedVersionedFixture(t)
	objectID, versions := twoVersions(t, v, []byte("first"), []byte("second"))
	older, newer := versions[0].id, versions[1].id
	v.assertOnlyCurrent(t, objectID, newer, len(versions))

	if _, err := v.h.RestoreObjectVersion(v.ctx, v.versionName(objectID, older), v.rv(t, objectID)); err != nil {
		t.Fatalf("RestoreObjectVersion: %v", err)
	}
	v.assertOnlyCurrent(t, objectID, older, len(versions))

	if _, err := v.h.DeleteObjectVersion(v.ctx, v.versionName(objectID, older), v.rv(t, objectID), false); err != nil {
		t.Fatalf("DeleteObjectVersion: %v", err)
	}
	v.assertOnlyCurrent(t, objectID, newer, len(versions)-1)
}

// The first overwrite of an object written before versioning was turned on
// dates the bytes it replaces, which no pointer named current.
func TestTheFirstOverwriteDatesTheBytesItReplaces(t *testing.T) {
	t.Parallel()
	v := seedVersionedFixture(t)
	mustExec(t, v.ctx, v.pool, `UPDATE buckets SET versioning_enabled = false WHERE name = $1`, v.f.bucket)
	objectID := uploadThrough(t, v.ctx, v.h, v.f, []byte("before versioning")).Object.ObjectID
	mustExec(t, v.ctx, v.pool, `UPDATE buckets SET versioning_enabled = true WHERE name = $1`, v.f.bucket)

	uploadThrough(t, v.ctx, v.h, v.f, []byte("after versioning"))
	versions := objectVersions(t, v.ctx, v.pool, objectID)
	if len(versions) != 2 {
		t.Fatalf("versions = %+v, want the earlier bytes and the overwrite", versions)
	}
	v.assertOnlyCurrent(t, objectID, versions[1].id, len(versions))
}

// An object in the trash reads as its delete marker, so every version with
// bytes is noncurrent there; its restore makes the newest one current again.
func TestTheTrashDatesTheVersionsAndARestoreClearsTheCurrent(t *testing.T) {
	t.Parallel()
	v := seedVersionedFixture(t)
	objectID, versions := twoVersions(t, v, []byte("first"), []byte("second"))
	newer := versions[1].id
	if err := v.h.DeleteObject(v.ctx, v.f.collection, objectID.String(), v.rv(t, objectID), false, false); err != nil {
		t.Fatalf("DeleteObject: %v", err)
	}
	var marker uuid.UUID
	if err := v.pool.QueryRow(v.ctx, `SELECT current_version_id FROM objects WHERE id = $1`, objectID).Scan(&marker); err != nil {
		t.Fatalf("read the current version: %v", err)
	}
	if marker == newer {
		t.Fatal("the trashed object still reads as its newest version, want a delete marker")
	}
	if dates := v.noncurrentDates(t, objectID); len(dates) != len(versions) {
		t.Errorf("%d versions dated noncurrent in the trash, want both with bytes: %v", len(dates), dates)
	}

	if _, err := v.h.RestoreObject(v.ctx, v.f.collection, objectID.String(), v.rv(t, objectID)); err != nil {
		t.Fatalf("RestoreObject: %v", err)
	}
	v.assertOnlyCurrent(t, objectID, newer, len(versions)+1)
}

// beforeNoncurrentDates is the last migration under which a version carried
// no noncurrent date; 161 adds it.
const beforeNoncurrentDates = 160

// Migrating dates every version that is not current, a delete marker the
// pointer names counting as current, and leaves the current one undated; on
// a row with no pointer, the version holding the object's key is current.
func TestMigratingDatesTheNoncurrentVersions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgresAt(t, beforeNoncurrentDates)
	db := stdlib.OpenDBFromPool(pool)
	t.Cleanup(func() { _ = db.Close() })
	f := seedFixture(t, ctx, pool)

	version := func(objectID uuid.UUID, key *string, marker bool) uuid.UUID {
		t.Helper()
		id := uuid.NewV7()
		mustExec(t, ctx, pool, `INSERT INTO object_versions (id, tenant_id, object_id, is_delete_marker, storage_key)
			VALUES ($1, $2, $3, $4, $5)`, id, f.tenantID, objectID, marker, key)
		return id
	}
	keyOf := func(objectID uuid.UUID) *string {
		t.Helper()
		var key string
		if err := pool.QueryRow(ctx, `SELECT storage_key FROM objects WHERE id = $1`, objectID).Scan(&key); err != nil {
			t.Fatal(err)
		}
		return &key
	}
	other := func() *string { k := f.tenantID.String() + "/_" + uuid.NewV7().String() + "/doc"; return &k }
	size := int64(1)
	seed := func(path string) uuid.UUID {
		return seedObject(t, ctx, pool, objectrow.Row{TenantID: f.tenantID, Collection: f.collection, Path: path,
			State: objectrow.StateAvailable, SizeBytes: &size})
	}

	pointed := seed("pointed")
	pointedOld := version(pointed, other(), false)
	pointedCur := version(pointed, keyOf(pointed), false)
	mustExec(t, ctx, pool, `UPDATE objects SET current_version_id = $2 WHERE id = $1`, pointed, pointedCur)

	unpointed := seed("unpointed")
	unpointedOld := version(unpointed, other(), false)
	unpointedCur := version(unpointed, keyOf(unpointed), false)

	trashed := seed("trashed")
	trashedBytes := version(trashed, keyOf(trashed), false)
	trashedMarker := version(trashed, nil, true)
	mustExec(t, ctx, pool, `UPDATE objects SET current_version_id = $2 WHERE id = $1`, trashed, trashedMarker)

	if err := goose.Up(db, "."); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	want := map[uuid.UUID]bool{
		pointedOld: true, pointedCur: false,
		unpointedOld: true, unpointedCur: false,
		trashedBytes: true, trashedMarker: false,
	}
	for id, dated := range want {
		var since *time.Time
		if err := pool.QueryRow(ctx, `SELECT noncurrent_since FROM object_versions WHERE id = $1`, id).Scan(&since); err != nil {
			t.Fatal(err)
		}
		if (since != nil) != dated {
			t.Errorf("version %s dated = %v, want %v", id, since != nil, dated)
		}
	}
}
