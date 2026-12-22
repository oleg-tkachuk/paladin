//go:build integration

package components

import (
	"encoding/json"
	"testing"
	"time"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	"github.com/oleg-tkachuk/paladin/backend/internal/eventtype"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
)

// expiryRuleAge is how old an object the test rule expires; the object it
// expires was committed twice as long ago.
const expiryRuleAge = 24 * time.Hour

// currentIsMarker reports whether the object's current version is a delete
// marker.
func (v versionedFixture) currentIsMarker(t *testing.T, objectID uuid.UUID) bool {
	t.Helper()
	var marker bool
	if err := v.pool.QueryRow(v.ctx, `SELECT v.is_delete_marker FROM objects o
		JOIN object_versions v ON v.id = o.current_version_id WHERE o.id = $1`, objectID).Scan(&marker); err != nil {
		t.Fatalf("read the current version: %v", err)
	}
	return marker
}

// A lifecycle expiry moves the object to the trash as DeleteObject does: in
// a versioned bucket it records the delete marker, current, and announces
// paladin.object.deleted, on the delete's transaction.
func TestALifecycleExpiryRecordsTheDeleteMarker(t *testing.T) {
	t.Parallel()
	v := seedVersionedFixture(t)
	objectID := uploadThrough(t, v.ctx, v.h, v.f, []byte("old")).Object.ObjectID
	mustExec(t, v.ctx, v.pool, `UPDATE objects SET committed_at = now() - $2::interval WHERE id = $1`,
		objectID, (2 * expiryRuleAge).String())
	rules, err := json.Marshal([]admindomain.LifecycleRule{{
		ID: "expire-old", Enabled: true, Expiration: &admindomain.LifecycleExpiration{After: expiryRuleAge},
	}})
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, v.ctx, v.pool, `UPDATE buckets SET lifecycle_rules = $2, provision_state = 'ready' WHERE name = $1`, v.f.bucket, rules)

	if err := v.lifecycleWorker().Tick(v.ctx); err != nil {
		t.Fatalf("tick: %v", err)
	}
	var state string
	if err := v.pool.QueryRow(v.ctx, `SELECT state FROM objects WHERE id = $1`, objectID).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != string(statemachine.StateDeleted) {
		t.Fatalf("state = %s, want the object in the trash", state)
	}
	if !v.currentIsMarker(t, objectID) {
		t.Error("the expired object does not read as its delete marker")
	}
	if n := v.events(t, eventtype.ObjectDeleted); n != 1 {
		t.Errorf("%d %s events, want the expiry's one", n, eventtype.ObjectDeleted)
	}
}

// A soft delete and a restore not made by the RPC (a batch delete and a
// batch restore) record the delete marker and take it off again: the
// restored object reads as the version that owns its bytes, current, with
// no noncurrent date.
func TestARestoreTakesTheMarkerOff(t *testing.T) {
	t.Parallel()
	v := seedVersionedFixture(t)
	objectID := uploadThrough(t, v.ctx, v.h, v.f, []byte("v1")).Object.ObjectID
	uploadThrough(t, v.ctx, v.h, v.f, []byte("v2"))
	before := v.currentVersion(t, objectID)
	sm := statemachine.New(v.pool)

	if err := sm.SoftDelete(v.ctx, objectID, 0); err != nil {
		t.Fatalf("SoftDelete: %v", err)
	}
	if !v.currentIsMarker(t, objectID) {
		t.Fatal("a soft delete left no delete marker current")
	}
	if err := sm.Restore(v.ctx, objectID); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := v.currentVersion(t, objectID); got != before {
		t.Fatalf("restored current version %v, want the one before the delete %v", got, before)
	}
	var dated bool
	if err := v.pool.QueryRow(v.ctx, `SELECT noncurrent_since IS NOT NULL FROM object_versions WHERE id = $1`, before).Scan(&dated); err != nil {
		t.Fatal(err)
	}
	if dated {
		t.Error("the restored current version still carries a noncurrent date")
	}
}

// A trashed object's lock belongs to the bytes the trash keeps: the version
// a lock attaches to is the one owning them, not the delete marker, and the
// database refuses a lock written on a marker.
