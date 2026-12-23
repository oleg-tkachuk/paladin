package statemachine

import (
	"context"
	"errors"
	"strings"
	"testing"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	repointCurrentID = uuid.MustParse("01990000-0000-7000-8000-0000000000a1")
	repointOlderID   = uuid.MustParse("01990000-0000-7000-8000-0000000000a2")
)

const (
	repointCurrentKey = "t/_current/doc.txt"
	repointOlderKey   = "t/_older/doc.txt"
	repointRV         = 7
)

// availableObject reads as repointCurrentID at repointCurrentKey.
func availableObject() repointObject {
	current := repointCurrentID
	return repointObject{
		state: string(StateAvailable), storageKey: repointCurrentKey,
		resourceVersion: repointRV, currentVersion: &current,
	}
}

func olderVersion() repointVersion {
	key := repointOlderKey
	return repointVersion{id: repointOlderID, storageKey: &key}
}

func currentVersion() repointVersion {
	key := repointCurrentKey
	return repointVersion{id: repointCurrentID, storageKey: &key}
}

func TestDecideRestore(t *testing.T) {
	t.Parallel()
	trashed := availableObject()
	trashed.state = string(StateDeleted)
	marker := olderVersion()
	marker.marker, marker.storageKey = true, nil
	keyless := olderVersion()
	keyless.storageKey = nil
	for name, tc := range map[string]struct {
		o       repointObject
		v       repointVersion
		rv      int64
		changed bool
		want    error
	}{
		"an older version":     {availableObject(), olderVersion(), repointRV, true, nil},
		"the current version":  {availableObject(), currentVersion(), repointRV, false, nil},
		"a trashed object":     {trashed, olderVersion(), repointRV, false, ErrObjectNotAvailable},
		"a stale version read": {availableObject(), olderVersion(), repointRV - 1, false, ErrConflict},
		"a delete marker":      {availableObject(), marker, repointRV, false, ErrVersionIsDeleteMarker},
		"a keyless version":    {availableObject(), keyless, repointRV, false, ErrVersionHasNoBytes},
	} {
		changed, err := decideRestore(tc.o, tc.v, tc.rv)
		if !errors.Is(err, tc.want) || changed != tc.changed {
			t.Errorf("%s: decideRestore = %v, %v; want %v, %v", name, changed, err, tc.changed, tc.want)
		}
	}
}

func TestDecideDelete(t *testing.T) {
	t.Parallel()
	trashed := availableObject()
	trashed.state = string(StateDeleted)
	marker := olderVersion()
	marker.marker, marker.storageKey = true, nil
	// A pointer from before versions had keys still names the version the
	// object reads as.
	pointerOnly := availableObject()
	pointerOnly.storageKey = repointOlderKey + "-elsewhere"
	for name, tc := range map[string]struct {
		o            repointObject
		v            repointVersion
		rv           int64
		holdsCurrent bool
		want         error
	}{
		"a noncurrent version":       {availableObject(), olderVersion(), repointRV, false, nil},
		"the current version":        {availableObject(), currentVersion(), repointRV, true, nil},
		"the version by its key":     {repointObject{state: string(StateAvailable), storageKey: repointOlderKey, resourceVersion: repointRV}, olderVersion(), repointRV, true, nil},
		"the version by its pointer": {pointerOnly, currentVersion(), repointRV, true, nil},
		"a trashed object":           {trashed, olderVersion(), repointRV, false, ErrObjectNotAvailable},
		"a stale version read":       {availableObject(), olderVersion(), repointRV + 1, false, ErrConflict},
		"a delete marker":            {availableObject(), marker, repointRV, false, ErrVersionIsDeleteMarker},
	} {
		holds, err := decideDelete(tc.o, tc.v, tc.rv)
		if !errors.Is(err, tc.want) || holds != tc.holdsCurrent {
			t.Errorf("%s: decideDelete = %v, %v; want %v, %v", name, holds, err, tc.holdsCurrent, tc.want)
		}
	}
}

// repointTx answers a repoint's reads from its fields and records every
// statement, reads and writes, in order.
type repointTx struct {
	pgx.Tx
	object      repointObject
	objectGone  bool
	version     repointVersion
	versionGone bool
	replacement string // "" is no version to move to
	deleteErr   error
	// markerLocked finds a later delete marker holding a lock in force.
	markerLocked bool
	statements   []string
	commits      int
}

func (tx *repointTx) record(sql string) { tx.statements = append(tx.statements, sql) }

func (tx *repointTx) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	tx.record(sql)
	switch {
	case strings.Contains(sql, "FROM objects WHERE id = $1 FOR UPDATE"):
		return scanFunc(func(dest ...any) error {
			if tx.objectGone {
				return pgx.ErrNoRows
			}
			*dest[0].(*string), *dest[1].(*string) = tx.object.state, tx.object.storageKey
			*dest[2].(*int64), *dest[3].(**uuid.UUID) = tx.object.resourceVersion, tx.object.currentVersion
			return nil
		})
	case strings.Contains(sql, "FOR UPDATE"):
		return scanFunc(func(dest ...any) error {
			if tx.versionGone {
				return pgx.ErrNoRows
			}
			*dest[0].(*uuid.UUID), *dest[1].(*bool), *dest[2].(**string) = tx.version.id, tx.version.marker, tx.version.storageKey
			return nil
		})
	case strings.Contains(sql, "JOIN object_locks l    ON l.version_id = m.id"):
		return scanFunc(func(dest ...any) error {
			if !tx.markerLocked {
				return pgx.ErrNoRows
			}
			*dest[0].(*string) = laterMarker
			return nil
		})
	case strings.Contains(sql, "LIMIT 1"):
		return scanFunc(func(dest ...any) error {
			if tx.replacement == "" {
				return pgx.ErrNoRows
			}
			*dest[0].(*uuid.UUID), *dest[1].(*string) = repointCurrentID, tx.replacement
			return nil
		})
	case strings.Contains(sql, "DELETE FROM object_versions"):
		return scanFunc(func(dest ...any) error {
			if tx.deleteErr != nil {
				return tx.deleteErr
			}
			*dest[0].(**string) = tx.version.storageKey
			return nil
		})
	}
	return scanFunc(func(...any) error { return errors.New("unexpected query: " + sql) })
}

func (tx *repointTx) Exec(_ context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
	tx.record(sql)
	return pgconn.NewCommandTag("UPDATE 1"), nil
}

func (tx *repointTx) Commit(context.Context) error   { tx.commits++; return nil }
func (tx *repointTx) Rollback(context.Context) error { return nil }

// indexOf is where the first statement containing marker ran; -1 if none.
func (tx *repointTx) indexOf(marker string) int {
	for i, s := range tx.statements {
		if strings.Contains(s, marker) {
			return i
		}
	}
	return -1
}

const (
	markPoint  = "UPDATE objects o"
	markDelete = "DELETE FROM object_versions"
	markOwe    = "INSERT INTO pending_purges"
	markBypass = "bypass_governance_retention"
)

func repointSM(tx *repointTx) *Transitioner {
	return &Transitioner{pool: &repointPoolOf{tx: tx}}
}

// repointPoolOf is a pool whose one transaction is tx.
type repointPoolOf struct {
	versionPool
	tx *repointTx
}

func (p *repointPoolOf) Begin(context.Context) (pgx.Tx, error) { return p.tx, nil }

// A delete of the version the object reads as moves the object first, then
// deletes the row and owes its key; the bypass is set only when asked, and
// before the delete.
func TestDeleteVersionInTxOrdersItsStatements(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		current bool
		bypass  bool
	}{
		"the current version":           {current: true},
		"an older version":              {},
		"an older version, bypassed":    {bypass: true},
		"the current version, bypassed": {current: true, bypass: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tx := &repointTx{object: availableObject(), version: olderVersion(), replacement: repointCurrentKey}
			if tc.current {
				tx.version = currentVersion()
			}
			var checked []string
			var announced []VersionDeletion
			out, err := repointSM(tx).DeleteVersionInTx(smCtx, versionObjectID, tx.version.id, repointRV, tc.bypass,
				func(_ context.Context, key string) error { checked = append(checked, key); return nil },
				func(_ context.Context, _ pgx.Tx, d VersionDeletion) error {
					announced = append(announced, d)
					return nil
				})
			if err != nil {
				t.Fatalf("DeleteVersionInTx: %v", err)
			}
			if len(announced) != 1 || announced[0] != out {
				t.Errorf("onDeleted saw %+v, want one call with %+v", announced, out)
			}
			point, owe, del, bypass := tx.indexOf(markPoint), tx.indexOf(markOwe), tx.indexOf(markDelete), tx.indexOf(markBypass)
			if tc.current != (point >= 0) || tc.current != (len(checked) == 1) || tc.current != (out.CurrentVersionID != uuid.Nil()) {
				t.Fatalf("moved the object: %v, checked %v, now %v; want a move %v", point >= 0, checked, out.CurrentVersionID, tc.current)
			}
			if tc.current && (point >= owe || owe >= del) {
				t.Errorf("statements ran point %d, owe %d, delete %d; want them in that order", point, owe, del)
			}
			if tc.bypass != (bypass >= 0) || (tc.bypass && bypass > del) {
				t.Errorf("bypass at %d, delete at %d; want a bypass %v before the delete", bypass, del, tc.bypass)
			}
			if out.StorageKey != *tx.version.storageKey || tx.commits != 1 {
				t.Errorf("owed %q, %d commits", out.StorageKey, tx.commits)
			}
		})
	}
}

func TestDeleteVersionInTxRefusals(t *testing.T) {
	t.Parallel()
	locked := &pgconn.PgError{Code: sqlStateCheckViolation, Message: "version is under legal hold"}
	for name, tc := range map[string]struct {
		tx      *repointTx
		check   error
		want    error
		deletes bool
	}{
		"the last version with bytes": {tx: &repointTx{object: availableObject(), version: currentVersion()}, want: ErrLastVersionWithBytes},
		"no such object":              {tx: &repointTx{objectGone: true}, want: ErrNotFound},
		"no such version":             {tx: &repointTx{object: availableObject(), versionGone: true}, want: ErrVersionNotFound},
		"the replacement has no bytes": {
			tx: &repointTx{object: availableObject(), version: currentVersion(), replacement: repointOlderKey}, check: errors.New("gone"),
		},
		"a lock refuses the delete": {
			tx: &repointTx{object: availableObject(), version: olderVersion(), deleteErr: locked}, want: ErrVersionLocked, deletes: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := repointSM(tc.tx).DeleteVersionInTx(smCtx, versionObjectID, repointOlderID, repointRV, false,
				func(context.Context, string) error { return tc.check },
				func(context.Context, pgx.Tx, VersionDeletion) error {
					t.Error("a refused delete ran onDeleted")
					return nil
				})
			if tc.want != nil && !errors.Is(err, tc.want) || err == nil {
				t.Fatalf("DeleteVersionInTx = %v, want %v", err, tc.want)
			}
			if (tc.tx.indexOf(markDelete) >= 0) != tc.deletes || tc.tx.commits != 0 {
				t.Errorf("deleted: %v, commits %d", tc.tx.indexOf(markDelete) >= 0, tc.tx.commits)
			}
		})
	}
}

// A keyless version is deleted owing nothing: the debt's SQL skips a row
// with no key, and the deletion says it owed none.
func TestDeleteVersionInTxOfAKeylessVersion(t *testing.T) {
	t.Parallel()
	keyless := olderVersion()
	keyless.storageKey = nil
	tx := &repointTx{object: availableObject(), version: keyless}
	out, err := repointSM(tx).DeleteVersionInTx(smCtx, versionObjectID, repointOlderID, repointRV, false, nil, nil)
	if err != nil || out.StorageKey != "" {
		t.Fatalf("DeleteVersionInTx = %+v, %v; want no key owed", out, err)
	}
}

// A restore copies the version onto the object and runs its callback; one
// that changes nothing runs neither.
func TestRestoreVersionInTx(t *testing.T) {
	t.Parallel()
	tx := &repointTx{object: availableObject(), version: olderVersion()}
	called := 0
	changed, err := repointSM(tx).RestoreVersionInTx(smCtx, versionObjectID, repointOlderID, repointRV,
		func(context.Context, pgx.Tx) error { called++; return nil })
	if err != nil || !changed || called != 1 || tx.indexOf(markPoint) < 0 || tx.commits != 1 {
		t.Fatalf("restore = %v, %v; callback %d, pointed %v, commits %d", changed, err, called, tx.indexOf(markPoint) >= 0, tx.commits)
	}

	tx = &repointTx{object: availableObject(), version: currentVersion()}
	changed, err = repointSM(tx).RestoreVersionInTx(smCtx, versionObjectID, repointCurrentID, repointRV,
		func(context.Context, pgx.Tx) error { called++; return nil })
	if err != nil || changed || called != 1 || tx.indexOf(markPoint) >= 0 {
		t.Fatalf("a restore of the current version = %v, %v; callback %d, pointed %v", changed, err, called, tx.indexOf(markPoint) >= 0)
	}
}

// An onDeleted that fails rolls the delete back: the event and the delete
// commit together or not at all.
func TestDeleteVersionInTxRollsBackWhenItsEventFails(t *testing.T) {
	t.Parallel()
	tx := &repointTx{object: availableObject(), version: olderVersion()}
	_, err := repointSM(tx).DeleteVersionInTx(smCtx, versionObjectID, repointOlderID, repointRV, false, nil,
		func(context.Context, pgx.Tx, VersionDeletion) error { return errors.New("outbox down") })
	if err == nil || tx.commits != 0 {
		t.Fatalf("DeleteVersionInTx = %v with %d commits, want an error and none", err, tx.commits)
	}
}

// A later delete marker's lock in force refuses the delete before anything is
// deleted or owed.
func TestDeleteVersionInTxRefusesAVersionAMarkersLockHolds(t *testing.T) {
	t.Parallel()
	tx := &repointTx{object: availableObject(), version: olderVersion(), markerLocked: true}
	_, err := repointSM(tx).DeleteVersionInTx(smCtx, versionObjectID, tx.version.id, repointRV, false, nil, nil)
	if !errors.Is(err, ErrVersionLocked) {
		t.Fatalf("DeleteVersionInTx = %v, want ErrVersionLocked", err)
	}
	if tx.indexOf(markDelete) >= 0 || tx.indexOf(markOwe) >= 0 || tx.commits != 0 {
		t.Errorf("statements %v, commits %d; want nothing deleted, owed or committed", tx.statements, tx.commits)
	}
}
