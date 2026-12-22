package eventingest

import (
	"context"
	"errors"
	"testing"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
)

// An uploaded event at a path no object row records is a new version's
// (ADR-0054): found by its key, it promotes the version.

const versionEventPath = "t/_v/a.txt"

// versionLookup answers the PENDING version at a path, or err.
type versionLookup struct {
	row sqlc.LookupPendingVersionByStorageKeyRow
	err error
	got string
}

func (l *versionLookup) LookupPendingVersionByStorageKey(_ context.Context, _ pgtype.UUID, key *string) (sqlc.LookupPendingVersionByStorageKeyRow, error) {
	l.got = *key
	return l.row, l.err
}

// recordingVersionPromoter records a version promote and runs its callback.
type recordingVersionPromoter struct {
	changed bool
	err     error
	calls   int
	id      uuid.UUID
	placed  *statemachine.Placement
}

func (p *recordingVersionPromoter) PromoteVersionInTx(ctx context.Context, versionID uuid.UUID, placed *statemachine.Placement, _ string, _ int64, _, _ string, _ statemachine.Source, onPromoted func(context.Context, pgx.Tx) error) (statemachine.VersionPromotion, error) {
	p.calls++
	p.id, p.placed = versionID, placed
	if p.err != nil {
		return statemachine.VersionPromotion{}, p.err
	}
	if p.changed {
		if err := onPromoted(ctx, nil); err != nil {
			return statemachine.VersionPromotion{}, err
		}
	}
	return statemachine.VersionPromotion{Changed: p.changed}, nil
}

func pendingVersionRow(versionID uuid.UUID) sqlc.LookupPendingVersionByStorageKeyRow {
	return sqlc.LookupPendingVersionByStorageKeyRow{
		VersionID: pgtype.UUID{Bytes: versionID, Valid: true}, ObjectID: pgtype.UUID{Bytes: uuid.New(), Valid: true},
		ObjectPath: "a.txt", CollectionName: "docs",
		AnchorBackendName: foundBackend, AnchorBucketName: foundBucket,
	}
}

func versionEvent(bucket string) CloudEvent {
	ev := uploadedEvent(uuid.New(), "docs", "a.txt")
	ev.SubjectFields.StoragePath = versionEventPath
	ev.SubjectFields.Bucket = bucket
	return ev
}

func TestHandlePromotesAPendingVersionAtTheEventsPath(t *testing.T) {
	versionID := uuid.New()
	versions := &versionLookup{row: pendingVersionRow(versionID)}
	p := &recordingVersionPromoter{changed: true}
	audit := &recordedAudit{}
	h := &PromoteHandler{Lookup: &fakeLookup{}, Versions: versions, VersionPromoter: p, Audit: audit, Logger: zap.NewNop()}

	if err := h.Handle(context.Background(), versionEvent(foundBucket)); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if versions.got != versionEventPath {
		t.Errorf("looked up %q, want the event's path", versions.got)
	}
	if p.calls != 1 || p.id != versionID {
		t.Fatalf("promoted %d times, version %v; want once, %v", p.calls, p.id, versionID)
	}
	want := statemachine.Placement{BackendID: foundBackend, Bucket: foundBucket}
	if p.placed == nil || *p.placed != want {
		t.Errorf("placed at %+v, want the anchor %+v", p.placed, want)
	}
	if len(audit.rows) != 1 || audit.rows[0].Action != actionObjectUploaded {
		t.Errorf("audit = %+v, want one upload", audit.rows)
	}
}

func TestHandleVersionEventOutcomes(t *testing.T) {
	boom := errors.New("connection reset")
	cases := []struct {
		name       string
		lookupErr  error
		promoteErr error
		bucket     string
		wantCalls  int
		wantErr    bool
	}{
		{"no pending version either", pgx.ErrNoRows, nil, foundBucket, 0, false},
		{"the lookup fails", boom, nil, foundBucket, 0, true},
		{"from another bucket", nil, nil, "dedicated", 0, false},
		{"bytes break the registration", nil, &statemachine.ContentMismatchError{Field: "size"}, foundBucket, 1, false},
		{"the object left AVAILABLE", nil, statemachine.ErrObjectNotAvailable, foundBucket, 1, false},
		{"the object's bytes moved", nil, statemachine.ErrVersionPlacement, foundBucket, 1, false},
		{"not anchored there", nil, &statemachine.NotAnchoredError{}, foundBucket, 1, false},
		{"the promote fails", nil, boom, foundBucket, 1, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			versions := &versionLookup{row: pendingVersionRow(uuid.New()), err: tc.lookupErr}
			p := &recordingVersionPromoter{err: tc.promoteErr}
			audit := &recordedAudit{}
			h := &PromoteHandler{Lookup: &fakeLookup{}, Versions: versions, VersionPromoter: p, Audit: audit, Logger: zap.NewNop()}
			err := h.Handle(context.Background(), versionEvent(tc.bucket))
			if (err != nil) != tc.wantErr {
				t.Fatalf("Handle = %v, want error %v (a retry for a failure, an ack otherwise)", err, tc.wantErr)
			}
			if p.calls != tc.wantCalls {
				t.Fatalf("promoted %d times, want %d", p.calls, tc.wantCalls)
			}
			if len(audit.rows) != 0 {
				t.Errorf("an unpromoted version was recorded: %+v", audit.rows)
			}
		})
	}
}

// Without the version collaborators an event no row owns is skipped, as
// before versions had keys.
func TestHandleSkipsAVersionEventUnwired(t *testing.T) {
	h := &PromoteHandler{Lookup: &fakeLookup{}, Logger: zap.NewNop()}
	if err := h.Handle(context.Background(), versionEvent(foundBucket)); err != nil {
		t.Fatalf("Handle = %v, want the event acknowledged", err)
	}
}
