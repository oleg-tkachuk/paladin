package worker

import (
	"context"
	"errors"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
)

// An expired PENDING version (ADR-0054) is settled from the store's answer:
// bytes where its URL was signed are promoted, anything else discards it.

type fakeVersionHead struct {
	found bool
	err   error
}

func (f fakeVersionHead) HeadVersion(context.Context, uuid.UUID) (string, int64, string, string, statemachine.Placement, bool, error) {
	return "etag", 3, "", "seq", statemachine.Placement{BackendID: "b", Bucket: "k"}, f.found, f.err
}

type fakeVersionSettler struct {
	promoteErr error
	discardErr error
	promoted   int
	discarded  []statemachine.FailureReason
}

func (f *fakeVersionSettler) PromoteVersionInTx(context.Context, uuid.UUID, *statemachine.Placement, string, int64, string, string, statemachine.Source, func(context.Context, pgx.Tx) error) (statemachine.VersionPromotion, error) {
	f.promoted++
	return statemachine.VersionPromotion{Changed: f.promoteErr == nil}, f.promoteErr
}

func (f *fakeVersionSettler) DiscardExpiredVersion(_ context.Context, _ uuid.UUID, _ time.Duration, reason statemachine.FailureReason) (bool, error) {
	f.discarded = append(f.discarded, reason)
	return true, f.discardErr
}

func TestReconcileVersion(t *testing.T) {
	boom := errors.New("connection reset")
	cases := []struct {
		name         string
		head         fakeVersionHead
		promoteErr   error
		discardErr   error
		wantPromoted int
		wantDiscard  []statemachine.FailureReason
		wantErr      bool
	}{
		{"bytes uploaded", fakeVersionHead{found: true}, nil, nil, 1, nil, false},
		{"nothing uploaded", fakeVersionHead{}, nil, nil, 0, []statemachine.FailureReason{statemachine.FailedPresignExpired}, false},
		{"bytes break the registration", fakeVersionHead{found: true}, &statemachine.ContentMismatchError{Field: "size"}, nil, 1, []statemachine.FailureReason{statemachine.FailedContentMismatch}, false},
		{"the object left AVAILABLE", fakeVersionHead{found: true}, statemachine.ErrObjectNotAvailable, nil, 1, []statemachine.FailureReason{statemachine.FailedPresignExpired}, false},
		{"the object's bytes moved", fakeVersionHead{found: true}, statemachine.ErrVersionPlacement, nil, 1, []statemachine.FailureReason{statemachine.FailedPresignExpired}, false},
		{"not anchored there", fakeVersionHead{found: true}, &statemachine.NotAnchoredError{}, nil, 1, []statemachine.FailureReason{statemachine.FailedPresignExpired}, false},
		{"the HEAD fails", fakeVersionHead{err: boom}, nil, nil, 0, nil, true},
		{"the promote fails", fakeVersionHead{found: true}, boom, nil, 1, nil, true},
		{"the discard fails", fakeVersionHead{}, nil, boom, 0, []statemachine.FailureReason{statemachine.FailedPresignExpired}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := NewReconcilerV2(nil, nil, ReconcilerV2Config{}, zap.NewNop())
			sm := &fakeVersionSettler{promoteErr: tc.promoteErr, discardErr: tc.discardErr}
			err := r.reconcileVersion(context.Background(), sm, tc.head, statemachine.ExpiredVersion{VersionID: uuid.NewV7(), ObjectID: uuid.NewV7()})
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, want error %v", err, tc.wantErr)
			}
			if sm.promoted != tc.wantPromoted {
				t.Errorf("promoted %d times, want %d", sm.promoted, tc.wantPromoted)
			}
			if len(sm.discarded) != len(tc.wantDiscard) || (len(tc.wantDiscard) == 1 && sm.discarded[0] != tc.wantDiscard[0]) {
				t.Errorf("discarded with %v, want %v", sm.discarded, tc.wantDiscard)
			}
		})
	}
}

// A probe that cannot HEAD versions leaves them to clients and events.
func TestReconcileVersionsNeedsAVersionProbe(t *testing.T) {
	r := NewReconcilerV2(nil, nil, ReconcilerV2Config{}, zap.NewNop())
	if err := r.reconcileVersions(context.Background()); err != nil {
		t.Fatalf("reconcileVersions = %v, want nothing done", err)
	}
}

// objectOnlyProbe HEADs objects and not versions.
type objectOnlyProbe struct{}

func (objectOnlyProbe) HeadByObjectID(context.Context, uuid.UUID) (string, int64, string, string, statemachine.Placement, bool, error) {
	return "", 0, "", "", statemachine.Placement{}, false, nil
}
func (objectOnlyProbe) DeleteByObjectID(context.Context, uuid.UUID) error { return nil }

// A reconciler whose probe cannot HEAD versions says so when it is built.
func TestNewReconcilerV2WarnsWithoutAVersionProbe(t *testing.T) {
	core, logs := observer.New(zap.WarnLevel)
	NewReconcilerV2(nil, objectOnlyProbe{}, ReconcilerV2Config{Events: NewEventRecorder(nil)}, zap.New(core))
	if n := logs.FilterMessageSnippet("cannot HEAD object versions").Len(); n != 1 {
		t.Fatalf("warnings = %v, want one naming the missing version probe", logs.All())
	}
}
