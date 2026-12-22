//go:build integration

package components

import (
	"crypto/rand"
	"testing"
	"time"
	"uuid"
)

// shareLinkTTL is how long the links the orphaning tests insert live.
const shareLinkTTL = time.Hour

// link inserts a share link on the object, pinning version (none when
// uuid.Nil()), as CreateShareLink does, and returns its id.
func (v versionedFixture) link(t *testing.T, objectID, version uuid.UUID) uuid.UUID {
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
	mustExec(t, v.ctx, v.pool, `INSERT INTO share_links (id, tenant_id, collection_id, object_id, version_id,
		    capability_id, root_capability_id, secret_hash, created_by, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'tester', $9)`,
		id, v.f.tenantID, v.f.collectionID, objectID, pinned, uuid.NewV7(), uuid.NewV7(), hash, time.Now().Add(shareLinkTTL))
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

	// Settle's record of a later write to the current version's key.
	mustExec(t, v.ctx, v.pool, `UPDATE objects SET etag = 'rewritten', bytes_written_at = clock_timestamp() WHERE id = $1`, objectID)
	if !v.orphaned(t, onOlder) {
		t.Error("a rewrite in place of the current version left its link serving")
	}
	if born := v.link(t, objectID, older); !v.orphaned(t, born) {
		t.Error("a link made on a version rewritten in place was born serving")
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
