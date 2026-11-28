package tenanth

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"uuid"

	"connectrpc.com/connect/v2"

	"github.com/oleg-tkachuk/paladin/backend/internal/migstate"
	"github.com/oleg-tkachuk/paladin/backend/internal/rpcerr"
)

// The version a test cancels at.
const cancelVersion = int64(3)

func TestCancelTenantStorageMigration(t *testing.T) {
	tid := uuid.New()

	t.Run("non-admin → permission denied", func(t *testing.T) {
		_, err := NewHandler(&fakeRepo{}, allow()).CancelTenantStorageMigration(principalCtx(tid), tid, cancelVersion)
		wantCode(t, err, connect.CodePermissionDenied)
	})

	t.Run("policy denies → permission denied, nothing cancelled", func(t *testing.T) {
		fr := &fakeRepo{cancelMigrationFn: func(context.Context, uuid.UUID, int64, string) (StorageMigration, error) {
			t.Error("a migration was cancelled past a denying policy")
			return StorageMigration{}, nil
		}}
		_, err := NewHandler(fr, deny()).CancelTenantStorageMigration(adminCtx(tid), tid, cancelVersion)
		wantCode(t, err, connect.CodePermissionDenied)
	})

	t.Run("no version → invalid argument", func(t *testing.T) {
		_, err := NewHandler(&fakeRepo{}, allow()).CancelTenantStorageMigration(adminCtx(tid), tid, 0)
		wantCode(t, err, connect.CodeInvalidArgument)
	})

	t.Run("cancelled: the version and who asked reach the repository", func(t *testing.T) {
		var gotVersion int64
		var gotReason string
		fr := &fakeRepo{cancelMigrationFn: func(_ context.Context, id uuid.UUID, v int64, reason string) (StorageMigration, error) {
			if id != tid {
				t.Errorf("cancelled tenant %s, want %s", id, tid)
			}
			gotVersion, gotReason = v, reason
			return StorageMigration{TenantID: id, State: migstate.RollingBack, Error: reason}, nil
		}}
		m, err := NewHandler(fr, allow()).CancelTenantStorageMigration(adminCtx(tid), tid, cancelVersion)
		if err != nil {
			t.Fatal(err)
		}
		if gotVersion != cancelVersion {
			t.Errorf("version %d, want %d", gotVersion, cancelVersion)
		}
		if want := fmt.Sprintf(reasonCancelledBy, "u1"); gotReason != want || m.Error != want {
			t.Errorf("reason %q (status %q), want %q", gotReason, m.Error, want)
		}
	})

	for name, tc := range map[string]struct {
		err  error
		want connect.Code
	}{
		"not cancellable → failed precondition": {fmt.Errorf("%w (state %q)", ErrStorageMigrationNotCancellable, migstate.Cleaned), connect.CodeFailedPrecondition},
		"stale version → aborted":               {ErrVersionMismatch, connect.CodeAborted},
		"none → not found":                      {ErrStorageMigrationNotFound, connect.CodeNotFound},
		"store down → internal":                 {errStoreDown, connect.CodeInternal},
		"held by a move → unavailable":          {fmt.Errorf("lock storage migration: %w", ErrStorageMigrationBusy), connect.CodeUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			fr := &fakeRepo{cancelMigrationFn: func(context.Context, uuid.UUID, int64, string) (StorageMigration, error) {
				return StorageMigration{}, tc.err
			}}
			_, err := NewHandler(fr, allow()).CancelTenantStorageMigration(adminCtx(tid), tid, cancelVersion)
			wantCode(t, err, tc.want)
		})
	}
}

// A cancel that waited out the lock timeout behind a move or a cleanup delete
// is answered Unavailable, so the caller retries, with a text naming the move
// in flight and nothing of the driver's; the failure log reads it as a
// refusal, not as the server failing.
func TestCancelTenantStorageMigrationBusy(t *testing.T) {
	tid := uuid.New()
	driver := errors.New("ERROR: canceling statement due to lock timeout (SQLSTATE 55P03)")
	fr := &fakeRepo{cancelMigrationFn: func(context.Context, uuid.UUID, int64, string) (StorageMigration, error) {
		return StorageMigration{}, busyError{cause: driver}
	}}
	_, err := NewHandler(fr, allow()).CancelTenantStorageMigration(adminCtx(tid), tid, cancelVersion)
	wantCode(t, err, connect.CodeUnavailable)
	cerr := new(connect.Error)
	if !errors.As(err, &cerr) || cerr.Message() != ErrStorageMigrationBusy.Error() {
		t.Errorf("message %q, want %q", cerr.Message(), ErrStorageMigrationBusy.Error())
	}
	if !rpcerr.Refused(err) {
		t.Error("a cancel held by a move is not a refusal")
	}
}

// A cancel whose rollback the schema refuses is a precondition naming the
// collection, and nothing of the schema's own text.
func TestCancelTenantStorageMigrationRollbackRefused(t *testing.T) {
	tid := uuid.New()
	const collection = "docs"
	schema := errors.New(`ERROR: new row for relation "collections" violates check constraint (SQLSTATE 23514)`)
	fr := &fakeRepo{cancelMigrationFn: func(context.Context, uuid.UUID, int64, string) (StorageMigration, error) {
		return StorageMigration{}, RollbackRefused(collection, schema)
	}}
	_, err := NewHandler(fr, allow()).CancelTenantStorageMigration(adminCtx(tid), tid, cancelVersion)
	wantCode(t, err, connect.CodeFailedPrecondition)
	cerr := new(connect.Error)
	if !errors.As(err, &cerr) {
		t.Fatalf("not a connect error: %v", err)
	}
	if want := fmt.Sprintf(rollbackRefusedText, ErrStorageMigrationRollbackRefused, collection); cerr.Message() != want {
		t.Errorf("message %q, want %q", cerr.Message(), want)
	}
}

// busyError is the busy refusal as the adapter returns it: it reads as
// ErrStorageMigrationBusy alone and keeps the driver's error behind it.
type busyError struct{ cause error }

func (e busyError) Error() string   { return ErrStorageMigrationBusy.Error() }
func (e busyError) Unwrap() []error { return []error{ErrStorageMigrationBusy, e.cause} }
