//go:build integration

package components

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
	"uuid"

	"connectrpc.com/connect/v2"
	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	objecth "github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	"github.com/oleg-tkachuk/paladin/backend/internal/eventtype"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
	"github.com/pressly/goose/v3"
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

// setExpirationRule gives the fixture's bucket one rule expiring objects
// older than expiryRuleAge.
func (v versionedFixture) setExpirationRule(t *testing.T) {
	t.Helper()
	rules, err := json.Marshal([]admindomain.LifecycleRule{{
		ID: "expire-old", Enabled: true, Expiration: &admindomain.LifecycleExpiration{After: expiryRuleAge},
	}})
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, v.ctx, v.pool, `UPDATE buckets SET lifecycle_rules = $2, provision_state = 'ready' WHERE name = $1`, v.f.bucket, rules)
}

// ageObject dates the object's commit past expiryRuleAge.
func (v versionedFixture) ageObject(t *testing.T, objectID uuid.UUID) {
	t.Helper()
	mustExec(t, v.ctx, v.pool, `UPDATE objects SET committed_at = now() - $2::interval WHERE id = $1`,
		objectID, (2 * expiryRuleAge).String())
}

// A lifecycle expiry moves the object to the trash as DeleteObject does: in
// a versioned bucket it records the delete marker, current, and announces
// paladin.object.deleted, on the delete's transaction.
func TestALifecycleExpiryRecordsTheDeleteMarker(t *testing.T) {
	t.Parallel()
	v := seedVersionedFixture(t)
	objectID := uploadThrough(t, v.ctx, v.h, v.f, []byte("old")).Object.ObjectID
	v.ageObject(t, objectID)
	v.setExpirationRule(t)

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
func TestATrashedObjectsLockHoldsItsBytes(t *testing.T) {
	t.Parallel()
	v := seedVersionedFixture(t)
	objectID := uploadThrough(t, v.ctx, v.h, v.f, []byte("kept in the trash")).Object.ObjectID
	bytesVersion := v.currentVersion(t, objectID)
	if err := statemachine.New(v.pool).SoftDelete(v.ctx, objectID, 0); err != nil {
		t.Fatalf("SoftDelete: %v", err)
	}
	marker := v.currentVersion(t, objectID)

	got, err := adapters.NewObjectVersionRepo(sqlc.New(v.pool)).BytesVersionID(v.ctx, objectID)
	if err != nil {
		t.Fatalf("BytesVersionID: %v", err)
	}
	if got != bytesVersion {
		t.Fatalf("a trashed object's lock attaches to %v, want the version owning its bytes %v", got, bytesVersion)
	}
	_, err = v.pool.Exec(v.ctx, `INSERT INTO object_locks (tenant_id, version_id, mode, retain_until, legal_hold)
		VALUES ($1, $2, 'GOVERNANCE', now() + interval '1 hour', false)`, v.f.tenantID, marker)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != pgerrcode.CheckViolation {
		t.Fatalf("a lock on a delete marker = %v, want a check violation", err)
	}
}

// beforeMarkerLockGuard is the last migration before 165 refused locks on
// delete markers.
const beforeMarkerLockGuard = 164

// The retention of the marker's lock, and the shorter one the bytes' own
// lock had, in the migration test.
const (
	markerLockRetention = 24 * time.Hour
	bytesLockRetention  = time.Hour
)

// 165 carries a lock already written on a delete marker to the version
// owning the object's bytes, merged with that version's own lock so nothing
// weakens: the later retain_until and either hold.
func TestMigrationCarriesAMarkersLockToTheBytes(t *testing.T) {
	t.Parallel()
	v := seedVersionedFixture(t)
	db := stdlib.OpenDBFromPool(v.pool)
	t.Cleanup(func() { _ = db.Close() })
	objectID := uploadThrough(t, v.ctx, v.h, v.f, []byte("locked in the trash")).Object.ObjectID
	bytesVersion := v.currentVersion(t, objectID)
	if err := statemachine.New(v.pool).SoftDelete(v.ctx, objectID, 0); err != nil {
		t.Fatalf("SoftDelete: %v", err)
	}
	marker := v.currentVersion(t, objectID)
	if err := goose.DownTo(db, ".", beforeMarkerLockGuard); err != nil {
		t.Fatalf("migrate down to %d: %v", beforeMarkerLockGuard, err)
	}
	mustExec(t, v.ctx, v.pool, `INSERT INTO object_locks (tenant_id, version_id, mode, retain_until, legal_hold)
		VALUES ($1, $2, 'GOVERNANCE', now() + $4::interval, true),
		       ($1, $3, 'GOVERNANCE', now() + $5::interval, false)`, v.f.tenantID, marker, bytesVersion,
		markerLockRetention.String(), bytesLockRetention.String())

	if err := goose.Up(db, "."); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	var hold bool
	var left time.Duration
	var until time.Time
	if err := v.pool.QueryRow(v.ctx, `SELECT legal_hold, retain_until FROM object_locks WHERE version_id = $1`, bytesVersion).
		Scan(&hold, &until); err != nil {
		t.Fatal(err)
	}
	left = time.Until(until)
	if !hold || left <= bytesLockRetention {
		t.Fatalf("the bytes' lock holds %v for %v, want the marker's hold and its %v", hold, left, markerLockRetention)
	}
	// The marker's own hold is lifted: no RPC reaches it now, and the purge
	// honours a lock on any version.
	var markerHold bool
	if err := v.pool.QueryRow(v.ctx, `SELECT legal_hold FROM object_locks WHERE version_id = $1`, marker).
		Scan(&markerHold); err != nil {
		t.Fatal(err)
	}
	if markerHold {
		t.Fatal("the marker keeps its legal hold after the migration")
	}
}

// An older marker's lock stays on the marker: which version it hid cannot be
// told, so none of them is locked by it, and the marker keeps its hold. The
// current marker's lock still reaches the bytes it hid. Trashed, locked,
// restored and written again, then trashed and locked again: the first bytes
// get nothing, the second bytes the second marker's retention.
func TestMigrationLeavesAnOlderMarkersLockInPlace(t *testing.T) {
	t.Parallel()
	v := seedVersionedFixture(t)
	db := stdlib.OpenDBFromPool(v.pool)
	t.Cleanup(func() { _ = db.Close() })
	sm := statemachine.New(v.pool)
	objectID := uploadThrough(t, v.ctx, v.h, v.f, []byte("v1")).Object.ObjectID
	first := v.currentVersion(t, objectID)
	if err := sm.SoftDelete(v.ctx, objectID, 0); err != nil {
		t.Fatal(err)
	}
	firstMarker := v.currentVersion(t, objectID)
	if err := sm.Restore(v.ctx, objectID); err != nil {
		t.Fatal(err)
	}
	uploadThrough(t, v.ctx, v.h, v.f, []byte("v2"))
	second := v.currentVersion(t, objectID)
	if err := sm.SoftDelete(v.ctx, objectID, 0); err != nil {
		t.Fatal(err)
	}
	secondMarker := v.currentVersion(t, objectID)
	if err := goose.DownTo(db, ".", beforeMarkerLockGuard); err != nil {
		t.Fatalf("migrate down to %d: %v", beforeMarkerLockGuard, err)
	}
	mustExec(t, v.ctx, v.pool, `INSERT INTO object_locks (tenant_id, version_id, legal_hold) VALUES ($1, $2, true)`,
		v.f.tenantID, firstMarker)
	mustExec(t, v.ctx, v.pool, `INSERT INTO object_locks (tenant_id, version_id, mode, retain_until, legal_hold)
		VALUES ($1, $2, 'COMPLIANCE', now() + $3::interval, false)`,
		v.f.tenantID, secondMarker, markerLockRetention.String())

	if err := goose.Up(db, "."); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	var firstLocks int
	if err := v.pool.QueryRow(v.ctx, `SELECT count(*) FROM object_locks WHERE version_id = $1`, first).
		Scan(&firstLocks); err != nil {
		t.Fatal(err)
	}
	if firstLocks != 0 {
		t.Errorf("the first bytes hold %d locks, want none: an older marker's lock is not carried", firstLocks)
	}
	var markerHold bool
	if err := v.pool.QueryRow(v.ctx, `SELECT legal_hold FROM object_locks WHERE version_id = $1`, firstMarker).
		Scan(&markerHold); err != nil {
		t.Fatal(err)
	}
	if !markerHold {
		t.Error("the older marker lost the hold the migration did not carry")
	}
	var mode *string
	if err := v.pool.QueryRow(v.ctx, `SELECT mode::text FROM object_locks WHERE version_id = $1`, second).
		Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode == nil || *mode != compliance {
		t.Errorf("the second bytes locked in mode %v, want the current marker's %s", mode, compliance)
	}
}

// compliance is the lock mode the migration test carries.
const compliance = "COMPLIANCE"

// A marker whose bytes no version owns keeps its hold: the migration lifts a
// hold only where it carried it.
func TestMigrationKeepsAHoldItCannotCarry(t *testing.T) {
	t.Parallel()
	v := seedVersionedFixture(t)
	db := stdlib.OpenDBFromPool(v.pool)
	t.Cleanup(func() { _ = db.Close() })
	objectID := uploadThrough(t, v.ctx, v.h, v.f, []byte("no owner")).Object.ObjectID
	bytesVersion := v.currentVersion(t, objectID)
	if err := statemachine.New(v.pool).SoftDelete(v.ctx, objectID, 0); err != nil {
		t.Fatal(err)
	}
	marker := v.currentVersion(t, objectID)
	if err := goose.DownTo(db, ".", beforeMarkerLockGuard); err != nil {
		t.Fatalf("migrate down to %d: %v", beforeMarkerLockGuard, err)
	}
	// The bytes' version as one recorded before versions had keys.
	mustExec(t, v.ctx, v.pool, `UPDATE object_versions SET storage_key = NULL WHERE id = $1`, bytesVersion)
	mustExec(t, v.ctx, v.pool, `INSERT INTO object_locks (tenant_id, version_id, legal_hold) VALUES ($1, $2, true)`,
		v.f.tenantID, marker)

	if err := goose.Up(db, "."); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	var hold bool
	if err := v.pool.QueryRow(v.ctx, `SELECT legal_hold FROM object_locks WHERE version_id = $1`, marker).Scan(&hold); err != nil {
		t.Fatal(err)
	}
	if !hold {
		t.Fatal("the migration lifted a hold it had nowhere to carry")
	}
}

// markerHeldObject writes v1, trashes it, restores it and, with writeAgain,
// writes v2, then puts lock on the delete marker as a lock set before
// migration 165 was, and migrates up: the marker is an older one, whose lock
// 165 leaves in place. It returns the object, v1 and v2 (Nil without
// writeAgain).
func (v versionedFixture) markerHeldObject(t *testing.T, lock markerLock, writeAgain bool) (objectID, first, second uuid.UUID) {
	t.Helper()
	db := stdlib.OpenDBFromPool(v.pool)
	t.Cleanup(func() { _ = db.Close() })
	sm := statemachine.New(v.pool)
	objectID = uploadThrough(t, v.ctx, v.h, v.f, []byte("v1")).Object.ObjectID
	first = v.currentVersion(t, objectID)
	if err := sm.SoftDelete(v.ctx, objectID, 0); err != nil {
		t.Fatal(err)
	}
	marker := v.currentVersion(t, objectID)
	if err := sm.Restore(v.ctx, objectID); err != nil {
		t.Fatal(err)
	}
	if writeAgain {
		uploadThrough(t, v.ctx, v.h, v.f, []byte("v2"))
		second = v.currentVersion(t, objectID)
	}
	if err := goose.DownTo(db, ".", beforeMarkerLockGuard); err != nil {
		t.Fatalf("migrate down to %d: %v", beforeMarkerLockGuard, err)
	}
	mustExec(t, v.ctx, v.pool, `INSERT INTO object_locks (tenant_id, version_id, mode, retain_until, legal_hold)
		VALUES ($1, $2, $3::object_lock_mode, CASE WHEN $3::text IS NOT NULL THEN now() + $4::interval END, $5)`,
		v.f.tenantID, marker, lock.mode, markerLockRetention.String(), lock.hold)
	if err := goose.Up(db, "."); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	return objectID, first, second
}

// markerLock is the lock markerHeldObject puts on the marker: a retention in
// mode, for markerLockRetention, when mode is set, and a legal hold.
type markerLock struct {
	mode *string
	hold bool
}

// The locks an older delete marker may hold.
var (
	markerLegalHold  = markerLock{hold: true}
	markerGovernance = markerLock{mode: ptr("GOVERNANCE")}
)

func (v versionedFixture) resourceVersion(t *testing.T, objectID uuid.UUID) int64 {
	t.Helper()
	var rv int64
	if err := v.pool.QueryRow(v.ctx, `SELECT resource_version FROM objects WHERE id = $1`, objectID).Scan(&rv); err != nil {
		t.Fatal(err)
	}
	return rv
}

// A version written before a delete marker that holds a lock cannot be
// deleted while the lock is in force: a legal hold refuses the delete with or
// without a governance bypass, a GOVERNANCE retention only without one.
func TestAnOlderMarkersLockHoldsTheVersionsBeforeIt(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		lock    markerLock
		bypass  bool
		deleted bool
	}{
		"a legal hold":                     {markerLegalHold, false, false},
		"a legal hold, bypassing":          {markerLegalHold, true, false},
		"a governance retention":           {markerGovernance, false, false},
		"a governance retention, bypassed": {markerGovernance, true, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			v := seedVersionedFixture(t)
			objectID, first, _ := v.markerHeldObject(t, tc.lock, true)
			_, err := statemachine.New(v.pool).DeleteVersionInTx(v.ctx, objectID, first,
				v.resourceVersion(t, objectID), tc.bypass, nil, nil)
			if tc.deleted {
				if err != nil {
					t.Fatalf("DeleteVersionInTx = %v, want the version deleted", err)
				}
				return
			}
			if !errors.Is(err, statemachine.ErrVersionLocked) {
				t.Fatalf("DeleteVersionInTx = %v, want ErrVersionLocked", err)
			}
		})
	}
}

// A noncurrent expiry leaves a version an older delete marker's lock holds.
func TestANoncurrentExpiryLeavesAVersionAMarkersLockHolds(t *testing.T) {
	t.Parallel()
	v := seedVersionedFixture(t)
	objectID, first, second := v.markerHeldObject(t, markerLegalHold, true)
	mustExec(t, v.ctx, v.pool, `UPDATE object_versions SET noncurrent_since = now() - $2::interval WHERE id = $1`,
		first, (2 * noncurrentRuleAge).String())
	v.setNoncurrentRule(t, 0)

	if err := v.lifecycleWorker().Tick(v.ctx); err != nil {
		t.Fatalf("tick: %v", err)
	}
	left := map[uuid.UUID]bool{}
	for _, r := range objectVersions(t, v.ctx, v.pool, objectID) {
		left[r.id] = true
	}
	if !left[first] || !left[second] {
		t.Errorf("versions left %v, want both: the first under the marker's hold, the second current", left)
	}
	// Nor does it list the version, to be refused on every tick.
	rows, err := sqlc.New(v.pool).ListExpirableNoncurrentVersions(v.ctx, 0,
		pgtype.Timestamptz{Time: time.Now(), Valid: true}, pgtype.UUID{Bytes: v.f.tenantID, Valid: true},
		v.f.collection, pgtype.UUID{}, pgtype.UUID{}, expirablePageSize)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if uuid.UUID(row.VersionID.Bytes) == first {
			t.Error("the expiry lists a version a later marker's hold keeps")
		}
	}
}

// expirablePageSize is the page the test lists expirable versions in.
const expirablePageSize = 100

// A replace in a bucket whose versioning was turned off does not delete the
// version it replaces while an older delete marker's lock holds it: trashed,
// locked and restored, the object reads as that version again.
func TestAReplaceKeepsAVersionAMarkersLockHolds(t *testing.T) {
	t.Parallel()
	v := seedVersionedFixture(t)
	objectID, first, _ := v.markerHeldObject(t, markerLegalHold, false)
	mustExec(t, v.ctx, v.pool, `UPDATE buckets SET versioning_enabled = false WHERE name = $1`, v.f.bucket)
	body := []byte("replacing the held bytes")
	next := registerReplace(t, v, body)
	putThrough(t, v.ctx, next, body)
	_, err := v.h.CompleteObject(v.ctx, objecth.CompleteObjectInput{
		Collection: v.f.collection, ObjectID: objectID.String(), VersionID: next.VersionID.String(),
	})
	if connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("CompleteObject = %v, want failed_precondition", err)
	}
	if v.currentVersion(t, objectID) != first {
		t.Error("the object no longer reads as the version the marker's lock holds")
	}
}
