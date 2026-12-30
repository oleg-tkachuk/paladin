//go:build integration

package components

import (
	"context"
	"crypto/rand"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5/pgxpool"
)

// shareLinkTTL is how long the links the orphaning tests insert live.
const shareLinkTTL = time.Hour

// link inserts a share link on the object, pinning version (none when
// uuid.Nil()) and the object's bytes_written_at as it reads now, as
// CreateShareLink does, and returns its id.
func (v versionedFixture) link(t *testing.T, objectID, version uuid.UUID) uuid.UUID {
	t.Helper()
	return v.linkAt(t, objectID, version, v.writtenAt(t, objectID))
}

// writtenAt reads the object's bytes_written_at.
func (v versionedFixture) writtenAt(t *testing.T, objectID uuid.UUID) *time.Time {
	t.Helper()
	var at *time.Time
	if err := v.pool.QueryRow(v.ctx, `SELECT bytes_written_at FROM objects WHERE id = $1`, objectID).Scan(&at); err != nil {
		t.Fatalf("read bytes_written_at of %s: %v", objectID, err)
	}
	return at
}

// linkAt is link with the bytes_written_at its read found, for a link made
// from a read taken before a change.
func (v versionedFixture) linkAt(t *testing.T, objectID, version uuid.UUID, writtenAt *time.Time) uuid.UUID {
	t.Helper()
	return insertShareLink(t, v.ctx, v.pool, v.f.tenantID, v.f.collectionID, objectID, version, writtenAt)
}

// insertShareLink inserts a link of tenant on the object, pinning version
// (none when uuid.Nil()) and writtenAt, and returns its id.
func insertShareLink(t *testing.T, ctx context.Context, pool *pgxpool.Pool, tenant, collection, objectID, version uuid.UUID, writtenAt *time.Time) uuid.UUID {
	t.Helper()
	id := uuid.NewV7()
	hash := make([]byte, 32)
	if _, err := rand.Read(hash); err != nil {
		t.Fatal(err)
	}
	var pinned *uuid.UUID
	if version != uuid.Nil() {
		pinned = &version
	}
	mustExec(t, ctx, pool, `INSERT INTO share_links (id, tenant_id, collection_id, object_id, version_id,
		    bytes_written_at, capability_id, root_capability_id, secret_hash, created_by, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 'tester', $10)`,
		id, tenant, collection, objectID, pinned, writtenAt, uuid.NewV7(), uuid.NewV7(), hash, time.Now().Add(shareLinkTTL))
	return id
}

func (v versionedFixture) orphaned(t *testing.T, linkID uuid.UUID) bool {
	t.Helper()
	var at *time.Time
	if err := v.pool.QueryRow(v.ctx, `SELECT orphaned_at FROM share_links WHERE id = $1`, linkID).Scan(&at); err != nil {
		t.Fatalf("read link %s: %v", linkID, err)
	}
	return at != nil
}

// The changes that leave a link nothing to serve orphan it as they happen,
// not at its next redemption (migration 162): the delete of its version,
// a rewrite in place of its current version's bytes, the trash, a taint,
// and a link made on what is already gone is born orphaned. A repoint to
// another version orphans nothing.
func TestShareLinksAreOrphanedOnTheChange(t *testing.T) {
	t.Parallel()
	v := seedVersionedFixture(t)
	objectID, versions := twoVersions(t, v, []byte("first"), []byte("second"))
	older, newer := versions[0].id, versions[1].id
	onOlder, onNewer, unpinned := v.link(t, objectID, older), v.link(t, objectID, newer), v.link(t, objectID, uuid.Nil())

	if _, err := v.h.RestoreObjectVersion(v.ctx, v.versionName(objectID, older), v.rv(t, objectID)); err != nil {
		t.Fatalf("RestoreObjectVersion: %v", err)
	}
	for name, id := range map[string]uuid.UUID{"older": onOlder, "newer": onNewer, "unpinned": unpinned} {
		if v.orphaned(t, id) {
			t.Errorf("a restore orphaned the link on the %s version", name)
		}
	}

	// A move to another store records the ETag that store reported and
	// keeps bytes_written_at: the bytes are the same, so nothing is orphaned.
	mustExec(t, v.ctx, v.pool, `UPDATE objects SET etag = 'moved' WHERE id = $1`, objectID)
	if v.orphaned(t, onOlder) {
		t.Error("a move to another store orphaned the link on the current version")
	}
	if born := v.link(t, objectID, older); v.orphaned(t, born) {
		t.Error("a link made on a moved object was born orphaned")
	}

	// Settle's record of a later write to the current version's key.
	readBefore := v.writtenAt(t, objectID)
	mustExec(t, v.ctx, v.pool, `UPDATE objects SET etag = 'rewritten', bytes_written_at = clock_timestamp() WHERE id = $1`, objectID)
	if !v.orphaned(t, onOlder) {
		t.Error("a rewrite in place of the current version left its link serving")
	}
	if born := v.linkAt(t, objectID, older, readBefore); !v.orphaned(t, born) {
		t.Error("a link made from a read before a rewrite in place was born serving")
	}
	if v.orphaned(t, onNewer) {
		t.Error("a rewrite of the current version orphaned the link on another one")
	}

	if _, err := v.h.DeleteObjectVersion(v.ctx, v.versionName(objectID, newer), v.rv(t, objectID), false); err != nil {
		t.Fatalf("DeleteObjectVersion: %v", err)
	}
	if !v.orphaned(t, onNewer) {
		t.Error("the delete of a version left its link serving")
	}
	if v.orphaned(t, unpinned) {
		t.Error("the delete of a noncurrent version orphaned a link pinning none")
	}

	if err := v.h.DeleteObject(v.ctx, v.f.collection, objectID.String(), v.rv(t, objectID), false, false); err != nil {
		t.Fatalf("DeleteObject: %v", err)
	}
	if !v.orphaned(t, unpinned) {
		t.Error("the trash left a link to the object serving")
	}
	if born := v.link(t, objectID, older); !v.orphaned(t, born) {
		t.Error("a link made on an object in the trash was born serving")
	}
}

// A taint orphans every link to the object; one made on a tainted object
// is born orphaned.
func TestATaintOrphansTheObjectsShareLinks(t *testing.T) {
	t.Parallel()
	v := seedVersionedFixture(t)
	objectID := uploadThrough(t, v.ctx, v.h, v.f, []byte("only")).Object.ObjectID
	before := v.link(t, objectID, uuid.Nil())
	mustExec(t, v.ctx, v.pool, `UPDATE objects SET taint = '{malware}' WHERE id = $1`, objectID)
	if !v.orphaned(t, before) {
		t.Error("a taint left a link to the object serving")
	}
	if born := v.link(t, objectID, uuid.Nil()); !v.orphaned(t, born) {
		t.Error("a link made on a tainted object was born serving")
	}
}
