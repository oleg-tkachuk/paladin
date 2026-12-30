//go:build integration

package components

import (
	"errors"
	"testing"
	"time"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/eventtype"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
)

// objectState reads the object's state.
func (v versionedFixture) objectState(t *testing.T, objectID uuid.UUID) statemachine.State {
	t.Helper()
	var state string
	if err := v.pool.QueryRow(v.ctx, `SELECT state FROM objects WHERE id = $1`, objectID).Scan(&state); err != nil {
		t.Fatalf("read the object's state: %v", err)
	}
	return statemachine.State(state)
}

// lockVersion puts a lock on a version: a retention in mode ending
// retainFor from now (past when negative) unless mode is empty, and a hold.
func (v versionedFixture) lockVersion(t *testing.T, versionID uuid.UUID, mode string, retainFor time.Duration, hold bool) {
	t.Helper()
	mustExec(t, v.ctx, v.pool, `INSERT INTO object_locks (tenant_id, version_id, mode, retain_until, legal_hold)
		VALUES ($1, $2, NULLIF($3, '')::object_lock_mode,
		        CASE WHEN $3 <> '' THEN now() + $4::interval END, $5)`,
		v.f.tenantID, versionID, mode, retainFor.String(), hold)
}

// An expiration leaves an object whose current version is under a retention
// in force or a legal hold, and the delete itself refuses it; a lock that
// ended, or one on a noncurrent version alone, holds nothing back.
func TestALifecycleExpiryLeavesALockedObject(t *testing.T) {
	t.Parallel()
	const governance = "GOVERNANCE"
	for name, tc := range map[string]struct {
		mode       string
		retainFor  time.Duration
		hold       bool
		noncurrent bool
		expires    bool
	}{
		"a legal hold":                     {hold: true},
		"a compliance retention":           {mode: compliance, retainFor: time.Hour},
		"a governance retention":           {mode: governance, retainFor: time.Hour},
		"a retention that ended":           {mode: compliance, retainFor: -time.Hour, expires: true},
		"a released hold":                  {expires: true},
		"a hold on the noncurrent version": {hold: true, noncurrent: true, expires: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			v := seedVersionedFixture(t)
			objectID := uploadThrough(t, v.ctx, v.h, v.f, []byte("v1")).Object.ObjectID
			locked := v.currentVersion(t, objectID)
			if tc.noncurrent {
				uploadThrough(t, v.ctx, v.h, v.f, []byte("v2"))
			}
			v.lockVersion(t, locked, tc.mode, tc.retainFor, tc.hold)
			v.ageObject(t, objectID)
			v.setExpirationRule(t)

			if err := v.lifecycleWorker().Tick(v.ctx); err != nil {
				t.Fatalf("tick: %v", err)
			}
			wantState, wantEvents := statemachine.StateAvailable, 0
			if tc.expires {
				wantState, wantEvents = statemachine.StateDeleted, 1
			}
			if got := v.objectState(t, objectID); got != wantState {
				t.Errorf("state = %s, want %s", got, wantState)
			}
			if got := v.currentIsMarker(t, objectID); got != tc.expires {
				t.Errorf("reads as a delete marker = %v, want %v", got, tc.expires)
			}
			if n := v.events(t, eventtype.ObjectDeleted); n != wantEvents {
				t.Errorf("%d %s events, want %d", n, eventtype.ObjectDeleted, wantEvents)
			}
			if tc.expires {
				return
			}
			err := statemachine.New(v.pool).SoftDeleteUnlockedInTx(v.ctx, objectID, 0, nil)
			if !errors.Is(err, statemachine.ErrVersionLocked) {
				t.Errorf("SoftDeleteUnlockedInTx = %v, want ErrVersionLocked", err)
			}
		})
	}
}

// A hold an older delete marker still carries holds the version written
// before it, which the restored object reads as, from the expiry too.
func TestALifecycleExpiryLeavesAMarkerHeldObject(t *testing.T) {
	t.Parallel()
	v := seedVersionedFixture(t)
	objectID, _, _ := v.markerHeldObject(t, markerLegalHold, false)
	v.ageObject(t, objectID)
	v.setExpirationRule(t)

	if err := v.lifecycleWorker().Tick(v.ctx); err != nil {
		t.Fatalf("tick: %v", err)
	}
	if got := v.objectState(t, objectID); got != statemachine.StateAvailable {
		t.Errorf("state = %s, want the held object left", got)
	}
	err := statemachine.New(v.pool).SoftDeleteUnlockedInTx(v.ctx, objectID, 0, nil)
	if !errors.Is(err, statemachine.ErrVersionLocked) {
		t.Errorf("SoftDeleteUnlockedInTx = %v, want ErrVersionLocked", err)
	}
}

// blockedDeleteWait is how long the expiry's delete is given to show it
// waits for a hold being written.
const blockedDeleteWait = 300 * time.Millisecond

// A hold being written when the expiry's delete runs is waited for and then
// honoured, whether it is the version's first lock or a released one set
// again.
func TestALifecycleExpiryWaitsForAHoldBeingWritten(t *testing.T) {
	t.Parallel()
	for name, released := range map[string]bool{"a first hold": false, "a released hold set again": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			v := seedVersionedFixture(t)
			objectID := uploadThrough(t, v.ctx, v.h, v.f, []byte("v1")).Object.ObjectID
			version := v.currentVersion(t, objectID)
			if released {
				v.lockVersion(t, version, "", 0, false)
			}
			tx, err := v.pool.Begin(v.ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(v.ctx) }()
			if _, err := tx.Exec(v.ctx, `INSERT INTO object_locks (tenant_id, version_id, legal_hold) VALUES ($1, $2, true)
				ON CONFLICT (version_id) DO UPDATE SET legal_hold = true`, v.f.tenantID, version); err != nil {
				t.Fatalf("write the hold: %v", err)
			}
			done := make(chan error, 1)
			go func() { done <- statemachine.New(v.pool).SoftDeleteUnlockedInTx(v.ctx, objectID, 0, nil) }()
			select {
			case err := <-done:
				t.Fatalf("the delete did not wait for the hold: %v", err)
			case <-time.After(blockedDeleteWait):
			}
			if err := tx.Commit(v.ctx); err != nil {
				t.Fatal(err)
			}
			if err := <-done; !errors.Is(err, statemachine.ErrVersionLocked) {
				t.Fatalf("SoftDeleteUnlockedInTx = %v, want ErrVersionLocked", err)
			}
		})
	}
}
