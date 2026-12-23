package statemachine

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

// scanFunc is a pgx.Row that answers Scan with a function.
type scanFunc func(dest ...any) error

func (f scanFunc) Scan(dest ...any) error { return f(dest...) }

// versionFixture is what a version promote reads: the version's object, the
// object's state and placement, and the version's registration and anchor.
type versionFixture struct {
	missing      bool
	objectState  string
	placement    pgtype.UUID
	versionState string
	size         *int64
	checksum     *string
	anchorID     pgtype.UUID
	anchorBucket string
	// replaces marks a replacing upload; replacedMissing finds no version
	// holding the object's bytes; locked refuses the replaced version's
	// delete as a lock in force does; markerLocked finds a later delete
	// marker holding a lock in force.
	replaces        bool
	replacedMissing bool
	locked          bool
	markerLocked    bool
	// versioned is the bucket's versioning, read at the promote.
	versioned bool
}

var (
	replacedTenant  = uuid.MustParse("01990000-0000-7000-8000-00000000000e")
	replacedVersion = uuid.MustParse("01990000-0000-7000-8000-00000000000f")
	versionObjectID = uuid.MustParse("01990000-0000-7000-8000-00000000000a")
	promotedVersion = uuid.MustParse("01990000-0000-7000-8000-00000000000b")
	anchorBucketID  = pgtype.UUID{Bytes: uuid.MustParse("01990000-0000-7000-8000-00000000000c"), Valid: true}
	otherBucketID   = pgtype.UUID{Bytes: uuid.MustParse("01990000-0000-7000-8000-00000000000d"), Valid: true}
)

const (
	versionBackend = "primary"
	versionBucket  = "objects"
	// replacedSize and replacedKey are the replaced version's bytes.
	replacedSize int64 = 7
	replacedKey        = "t/_old/report.txt"
	// laterMarker is the delete marker whose lock holds the replaced version.
	laterMarker = "01990000-0000-7000-8000-000000000010"
)

// pendingVersion is a PENDING version of an AVAILABLE object, signed in the
// bucket the object's bytes are in, registered at 5 bytes.
func pendingVersion() versionFixture {
	return versionFixture{
		objectState: string(StateAvailable), placement: anchorBucketID,
		versionState: string(StatePending), size: i64(5),
		anchorID: anchorBucketID, anchorBucket: versionBucket,
	}
}

// versionTx is a pgx.Tx answering the promote's reads from a fixture and
// recording its writes.
type versionTx struct {
	pgx.Tx
	f         versionFixture
	execs     []string
	execArgs  [][]any
	commits   int
	rollbacks int
}

func (tx *versionTx) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	switch {
	case strings.Contains(sql, "SELECT object_id FROM object_versions"):
		return scanFunc(func(dest ...any) error {
			if tx.f.missing {
				return pgx.ErrNoRows
			}
			*dest[0].(*uuid.UUID) = versionObjectID
			return nil
		})
	case strings.Contains(sql, "SELECT b.versioning_enabled"):
		return scanFunc(func(dest ...any) error {
			*dest[0].(*bool) = tx.f.versioned
			return nil
		})
	case strings.Contains(sql, "SELECT v.tenant_id, v.id, COALESCE(v.size_bytes, 0), v.storage_key"):
		return scanFunc(func(dest ...any) error {
			if tx.f.replacedMissing {
				return pgx.ErrNoRows
			}
			*dest[0].(*uuid.UUID) = replacedTenant
			*dest[1].(*uuid.UUID) = replacedVersion
			*dest[2].(*int64) = replacedSize
			*dest[3].(*string) = replacedKey
			return nil
		})
	case strings.Contains(sql, "JOIN object_locks l    ON l.version_id = m.id"):
		return scanFunc(func(dest ...any) error {
			if !tx.f.markerLocked {
				return pgx.ErrNoRows
			}
			*dest[0].(*string) = laterMarker
			return nil
		})
	case strings.Contains(sql, "DELETE FROM object_versions WHERE id = $1 AND object_id = $2"):
		return scanFunc(func(dest ...any) error {
			if tx.f.locked {
				return &pgconn.PgError{Code: sqlStateCheckViolation, Message: "object version is under legal hold"}
			}
			key := replacedKey
			*dest[0].(**string) = &key
			return nil
		})
	case strings.Contains(sql, "FROM objects WHERE id = $1 FOR UPDATE"):
		return scanFunc(func(dest ...any) error {
			*dest[0].(*string) = tx.f.objectState
			*dest[1].(*pgtype.UUID) = tx.f.placement
			return nil
		})
	default:
		return scanFunc(func(dest ...any) error {
			*dest[0].(*string) = tx.f.versionState
			*dest[1].(**int64) = tx.f.size
			*dest[2].(**string) = tx.f.checksum
			*dest[3].(**string) = str(versionBackend)
			*dest[4].(**string) = str(tx.f.anchorBucket)
			*dest[5].(*pgtype.UUID) = tx.f.anchorID
			*dest[6].(*bool) = tx.f.replaces
			return nil
		})
	}
}

func (tx *versionTx) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	tx.execs = append(tx.execs, sql)
	tx.execArgs = append(tx.execArgs, args)
	return pgconn.NewCommandTag("UPDATE 1"), nil
}

// argsOf is the arguments of the statement containing sql.
func (tx *versionTx) argsOf(t *testing.T, sql string) []any {
	t.Helper()
	for i, e := range tx.execs {
		if strings.Contains(e, sql) {
			return tx.execArgs[i]
		}
	}
	t.Fatalf("no statement %q among %v", sql, tx.execs)
	return nil
}

func (tx *versionTx) Commit(context.Context) error   { tx.commits++; return nil }
func (tx *versionTx) Rollback(context.Context) error { tx.rollbacks++; return nil }

// versionPool begins tx and answers a discard with row.
type versionPool struct {
	tx  *versionTx
	row pgx.Row
}

func (p *versionPool) Begin(context.Context) (pgx.Tx, error) { return p.tx, nil }
func (p *versionPool) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}
func (p *versionPool) QueryRow(context.Context, string, ...any) pgx.Row { return p.row }
func (p *versionPool) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, errors.New("unused")
}

func promoteVersion(t *testing.T, f versionFixture, placed *Placement, size int64, onPromoted func(context.Context, pgx.Tx) error) (*versionTx, bool, error) {
	t.Helper()
	tx, p, err := promoteVersionWith(t, f, placed, size, nil, onPromoted)
	return tx, p.Changed, err
}

// promoteVersionWith is promoteVersion with a ReplacedHook, answering the
// whole VersionPromotion.
func promoteVersionWith(t *testing.T, f versionFixture, placed *Placement, size int64, hook ReplacedHook, onPromoted func(context.Context, pgx.Tx) error) (*versionTx, VersionPromotion, error) {
	t.Helper()
	tx := &versionTx{f: f}
	sm := &Transitioner{pool: &versionPool{tx: tx}, replaced: hook}
	p, err := sm.PromoteVersionInTx(smCtx, promotedVersion, placed, "etag-2", size, "", "", SourceRPC, onPromoted)
	return tx, p, err
}

// A replacing upload deletes the version the object read as once the new
// one is current, owes its key, runs the hook on the same transaction and
// reports it; a lock in force on it refuses the promote, and nothing is
// committed.
func TestPromoteVersionReplaces(t *testing.T) {
	t.Parallel()
	want := ReplacedVersion{TenantID: replacedTenant, ObjectID: versionObjectID, VersionID: replacedVersion, SizeBytes: replacedSize, StorageKey: replacedKey}
	cases := []struct {
		name         string
		mutate       func(*versionFixture)
		wantReplaced *ReplacedVersion
		wantErr      error
	}{
		{name: "an upload that does not replace", mutate: func(f *versionFixture) { f.replaces = false }},
		{name: "replaces the current version", wantReplaced: &want},
		{name: "no version holds the bytes", mutate: func(f *versionFixture) { f.replacedMissing = true }},
		{name: "versioning was turned on since", mutate: func(f *versionFixture) { f.versioned = true }},
		{name: "the current version is locked", mutate: func(f *versionFixture) { f.locked = true }, wantErr: ErrVersionLocked},
		{name: "a later delete marker's lock holds it", mutate: func(f *versionFixture) { f.markerLocked = true }, wantErr: ErrVersionLocked},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := pendingVersion()
			f.replaces = true
			if tc.mutate != nil {
				tc.mutate(&f)
			}
			var hooked []ReplacedVersion
			hook := func(_ context.Context, _ pgx.Tx, r ReplacedVersion) error {
				hooked = append(hooked, r)
				return nil
			}
			tx, p, err := promoteVersionWith(t, f, nil, 5, hook, nil)
			if !errors.Is(err, tc.wantErr) || (tc.wantErr == nil && err != nil) {
				t.Fatalf("PromoteVersionInTx error = %v, want %v", err, tc.wantErr)
			}
			if tc.wantErr != nil {
				if tx.commits != 0 || p.Changed || len(hooked) != 0 {
					t.Errorf("a refused replace committed %d times, changed %v, hooked %d", tx.commits, p.Changed, len(hooked))
				}
				return
			}
			if !p.Changed || tx.commits != 1 {
				t.Fatalf("changed %v, commits %d; want one committed promote", p.Changed, tx.commits)
			}
			switch {
			case tc.wantReplaced == nil && (p.Replaced != nil || len(hooked) != 0):
				t.Errorf("replaced %+v, hooked %d; want none", p.Replaced, len(hooked))
			case tc.wantReplaced != nil && (p.Replaced == nil || *p.Replaced != *tc.wantReplaced || len(hooked) != 1 || hooked[0] != *tc.wantReplaced):
				t.Errorf("replaced %+v, hooked %+v; want %+v once", p.Replaced, hooked, *tc.wantReplaced)
			}
			owed, orphaned := false, false
			for _, sql := range tx.execs {
				owed = owed || strings.Contains(sql, "INSERT INTO pending_purges")
				orphaned = orphaned || strings.Contains(sql, "UPDATE share_links")
			}
			if owed != (tc.wantReplaced != nil) || orphaned != (tc.wantReplaced != nil) {
				t.Errorf("key owed %v, unpinned links orphaned %v; want both %v", owed, orphaned, tc.wantReplaced != nil)
			}
		})
	}
}

// A hook that fails rolls the replace and the promote back.
func TestPromoteVersionRollsBackOnReplacedHookError(t *testing.T) {
	t.Parallel()
	boom := errors.New("outbox down")
	f := pendingVersion()
	f.replaces = true
	tx, p, err := promoteVersionWith(t, f, nil, 5, func(context.Context, pgx.Tx, ReplacedVersion) error { return boom }, nil)
	if p.Changed || !errors.Is(err, boom) || tx.commits != 0 {
		t.Fatalf("changed %v, err %v, commits %d; want rolled back with the hook's error", p.Changed, err, tx.commits)
	}
}

// A promote confirms the version and moves the object onto it, in that
// order — the trigger lets the object's key move only to an AVAILABLE
// current version's — after making sure a version holds the bytes the
// object leaves, and runs the caller's event on the same transaction.
func TestPromoteVersionMakesItCurrentOnOneTransaction(t *testing.T) {
	t.Parallel()
	var called bool
	tx, changed, err := promoteVersion(t, pendingVersion(), nil, 5, func(context.Context, pgx.Tx) error {
		called = true
		return nil
	})
	if err != nil || !changed {
		t.Fatalf("PromoteVersionInTx = %v, %v; want true, nil", changed, err)
	}
	if !called || tx.commits != 1 {
		t.Fatalf("callback run %v, commits %d; want the event and one commit", called, tx.commits)
	}
	// The object's bytes, recorded as a version, are locked by the bucket's
	// default as the promoted version is.
	want := []string{"SET storage_key = o.storage_key", "INSERT INTO object_versions", "INSERT INTO object_locks", "SET state = 'AVAILABLE'", "SET storage_key = v.storage_key", "INSERT INTO object_locks"}
	if len(tx.execs) != len(want) {
		t.Fatalf("statements = %d, want %d: %v", len(tx.execs), len(want), tx.execs)
	}
	for i, w := range want {
		if !strings.Contains(tx.execs[i], w) {
			t.Errorf("statement %d does not %q:\n%s", i, w, tx.execs[i])
		}
	}
	point := tx.argsOf(t, "SET storage_key = v.storage_key")
	if point[2] != anchorBucketID || point[3] != false {
		t.Errorf("object pointed with placement %v, settled %v; want the version's anchor, unsettled", point[2], point[3])
	}
}

// Nothing changes, and nothing is announced, when the version cannot be
// promoted: each refusal leaves it PENDING for whoever settles it.
func TestPromoteVersionRefusals(t *testing.T) {
	t.Parallel()
	other := &Placement{BackendID: versionBackend, Bucket: "elsewhere"}
	cases := []struct {
		name    string
		mutate  func(*versionFixture)
		placed  *Placement
		size    int64
		wantErr error
	}{
		{name: "gone", mutate: func(f *versionFixture) { f.missing = true }, size: 5},
		{name: "promoted already", mutate: func(f *versionFixture) { f.versionState = string(StateAvailable) }, size: 5},
		{name: "bytes of another size", size: 6, wantErr: ErrContentMismatch},
		{name: "bytes in another bucket", placed: other, size: 5, wantErr: ErrNotAnchored},
		{name: "object in the trash", mutate: func(f *versionFixture) { f.objectState = string(StateDeleted) }, size: 5, wantErr: ErrObjectNotAvailable},
		{name: "object placed elsewhere", mutate: func(f *versionFixture) { f.placement = otherBucketID }, size: 5, wantErr: ErrVersionPlacement},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := pendingVersion()
			if tc.mutate != nil {
				tc.mutate(&f)
			}
			tx, changed, err := promoteVersion(t, f, tc.placed, tc.size, func(context.Context, pgx.Tx) error {
				t.Error("an event announced for a promote that did not happen")
				return nil
			})
			if changed || !errors.Is(err, tc.wantErr) || (tc.wantErr == nil && err != nil) {
				t.Fatalf("PromoteVersionInTx = %v, %v; want false, %v", changed, err, tc.wantErr)
			}
			if len(tx.execs) != 0 || tx.commits != 0 {
				t.Errorf("wrote %d statements and committed %d times; want nothing", len(tx.execs), tx.commits)
			}
		})
	}
}

// An event that cannot be recorded rolls the promote back, so the
// at-least-once retry re-runs both (ADR-0003).
func TestPromoteVersionRollsBackOnCallbackError(t *testing.T) {
	t.Parallel()
	boom := errors.New("outbox down")
	tx, changed, err := promoteVersion(t, pendingVersion(), nil, 5, func(context.Context, pgx.Tx) error { return boom })
	if changed || !errors.Is(err, boom) {
		t.Fatalf("PromoteVersionInTx = %v, %v; want false, the callback's error", changed, err)
	}
	if tx.commits != 0 || tx.rollbacks == 0 {
		t.Errorf("commits %d, rollbacks %d; want rolled back", tx.commits, tx.rollbacks)
	}
}

// Bytes Paladin wrote itself leave no URL that can write the key again: the
// object's anchor is cleared at once.
func TestPromoteVersionSettledClearsTheAnchor(t *testing.T) {
	t.Parallel()
	tx, _, err := promoteVersion(t, pendingVersion(), &Placement{BackendID: versionBackend, Bucket: versionBucket, Settled: true}, 5, nil)
	if err != nil {
		t.Fatal(err)
	}
	if point := tx.argsOf(t, "SET storage_key = v.storage_key"); point[3] != true {
		t.Errorf("settled = %v, want true", point[3])
	}
}

// A discard reports whether it deleted the version; one whose row is gone
// or changed is no failure.
func TestDiscardVersion(t *testing.T) {
	t.Parallel()
	expiry := time.Now()
	deleted := scanFunc(func(dest ...any) error {
		*dest[0].(*uuid.UUID) = versionObjectID
		*dest[1].(*uuid.UUID) = fenceTenant
		*dest[2].(**string) = str("t/_v/key")
		*dest[3].(**time.Time) = &expiry
		return nil
	})
	gone := scanFunc(func(...any) error { return pgx.ErrNoRows })
	failed := scanFunc(func(...any) error { return errors.New("db down") })
	cases := []struct {
		name    string
		row     pgx.Row
		want    bool
		wantErr bool
	}{
		{name: "deleted", row: deleted, want: true},
		{name: "gone or changed", row: gone},
		{name: "failed", row: failed, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sm := &Transitioner{pool: &versionPool{row: tc.row}}
			got, err := sm.DiscardExpiredVersion(smCtx, promotedVersion, time.Minute, FailedPresignExpired)
			if got != tc.want || (err != nil) != tc.wantErr {
				t.Errorf("DiscardExpiredVersion = %v, %v; want %v, error %v", got, err, tc.want, tc.wantErr)
			}
			err = sm.DiscardVersion(smCtx, promotedVersion, FailedContentMismatch)
			if (err != nil) != tc.wantErr {
				t.Errorf("DiscardVersion = %v; want error %v", err, tc.wantErr)
			}
		})
	}
}
