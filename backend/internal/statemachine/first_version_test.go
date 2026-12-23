package statemachine

import (
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// Statements the first version's record runs, in order.
const (
	sqlRecordFirstVersion = "INSERT INTO object_versions"
	sqlMakeFirstCurrent   = "SET current_version_id"
	sqlLockByDefault      = "INSERT INTO object_locks"
)

// An object's first promote records its first version on the promote's own
// transaction: in a versioned bucket the row is written, made current and
// locked by the bucket's default; where the insert writes nothing
// (versioning off, or a version owns the key already) nothing follows it. A
// settled object reported written again records nothing.
func TestPromoteRecordsTheFirstVersion(t *testing.T) {
	cases := []struct {
		name  string
		state State
		tag   pgconn.CommandTag
		want  []string
	}{
		{"versioned bucket", StatePending, tag("INSERT 0 1"), []string{sqlRecordFirstVersion, sqlMakeFirstCurrent, sqlLockByDefault}},
		{"no version to record", StatePending, tag("INSERT 0 0"), []string{sqlRecordFirstVersion}},
		{"a settled object written again", StateAvailable, tag("INSERT 0 1"), nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ex := &fakeExec{tag: tc.tag, lockRow: fakeRow{state: string(tc.state), unanchored: tc.state != StatePending}, row: fakeRow{state: string(StateAvailable)}}
			if _, err := (&Transitioner{}).promote(smCtx, ex, objID, &anchorPlacement, "etag", 1, "", "seq-2", SourceRPC); err != nil {
				t.Fatalf("promote: %v", err)
			}
			got := versionStatements(ex.execs)
			if len(got) != len(tc.want) {
				t.Fatalf("version statements %v, want %v", got, tc.want)
			}
			for i, w := range tc.want {
				if got[i] != w {
					t.Errorf("statement %d = %q, want %q", i, got[i], w)
				}
			}
		})
	}
}

// A first version that cannot be recorded fails the promote, so the
// transaction rolls back rather than leaving an object with no version.
func TestPromoteFailsWhenTheFirstVersionCannotBeRecorded(t *testing.T) {
	cause := errors.New("db down")
	ex := &fakeExec{execErr: cause, lockRow: fakeRow{state: string(StatePending)}, row: fakeRow{state: string(StateAvailable)}}
	_, err := (&Transitioner{}).promote(smCtx, ex, objID, &anchorPlacement, "etag", 1, "", "", SourceRPC)
	if !errors.Is(err, cause) {
		t.Fatalf("err = %v, want %v", err, cause)
	}
}

// versionStatements picks, from execs, the statements the first version's
// record runs, by the names above.
func versionStatements(execs []string) []string {
	var got []string
	for _, e := range execs {
		for _, s := range []string{sqlRecordFirstVersion, sqlMakeFirstCurrent, sqlLockByDefault} {
			if strings.Contains(e, s) {
				got = append(got, s)
			}
		}
	}
	return got
}

// A soft delete records the delete marker on its own transaction: in a
// versioned bucket the marker is written and made current; where the insert
// writes nothing (versioning off) nothing follows it.
func TestSoftDeleteRecordsTheDeleteMarker(t *testing.T) {
	const sqlRecordMarker = "is_delete_marker, content_type"
	cases := []struct {
		name string
		tag  pgconn.CommandTag
		want int
	}{
		{"versioned bucket", tag("UPDATE 1"), 3},
		{"versioning off", tag("INSERT 0 0"), 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ex := &fakeExec{tag: tc.tag}
			// "INSERT 0 0" also answers the soft delete's own UPDATE with no
			// rows, so that case sets the update's row count apart.
			if tc.tag.RowsAffected() == 0 {
				ex = &fakeExec{tag: tag("UPDATE 1")}
				ex.tagFor = map[string]pgconn.CommandTag{sqlRecordMarker: tc.tag}
			}
			if err := (&Transitioner{}).softDelete(smCtx, ex, objID, 0); err != nil {
				t.Fatalf("softDelete: %v", err)
			}
			if len(ex.execs) != tc.want {
				t.Fatalf("statements %v, want %d", ex.execs, tc.want)
			}
			if !strings.Contains(ex.execs[1], sqlRecordMarker) {
				t.Errorf("statement 1 is not the marker:\n%s", ex.execs[1])
			}
			if tc.want == 3 && !strings.Contains(ex.execs[2], sqlMakeFirstCurrent) {
				t.Errorf("statement 2 does not make the marker current:\n%s", ex.execs[2])
			}
		})
	}
}

// A restore takes the delete marker off the current pointer on its own
// transaction; a restore that matched no trashed row stops before it.
func TestRestoreUnsetsTheDeleteMarker(t *testing.T) {
	const sqlUnsetMarker = "m.is_delete_marker"
	ex := &fakeExec{tag: tag("UPDATE 1")}
	if err := (&Transitioner{}).restore(smCtx, ex, objID); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if len(ex.execs) != 2 || !strings.Contains(ex.execs[1], sqlUnsetMarker) {
		t.Fatalf("statements %v, want the restore then the marker's undoing", ex.execs)
	}
	none := &fakeExec{tag: tag("UPDATE 0")}
	if err := (&Transitioner{}).restore(smCtx, none, objID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("restore of no trashed row = %v, want ErrNotFound", err)
	}
	if len(none.execs) != 1 {
		t.Fatalf("statements %v after a restore that matched nothing, want none", none.execs)
	}
}
