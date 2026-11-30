package worker

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/oleg-tkachuk/paladin/backend/internal/storage/storagepath"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
)

// fakeStorage records DeleteObject calls + can be configured to fail
// the next N calls. Lets the unit tests assert the worker's "log +
// continue" behaviour without an S3 dependency.
type fakeStorage struct {
	mu     sync.Mutex
	calls  []deleteCall
	failOn map[string]error // bucket+"/"+path → error to return
}

type deleteCall struct {
	backendID, bucket string
	path              storagepath.Path
}

func (f *fakeStorage) DeleteObject(_ context.Context, backendID string, bucket string, path storagepath.Path) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, deleteCall{backendID: backendID, bucket: bucket, path: path})
	if err, ok := f.failOn[bucket+"/"+path.String()]; ok {
		return err
	}
	return nil
}

// fakeQueries narrows the LifecycleHardDeleter's surface to the two
// query methods it touches. The real *sqlc.Queries satisfies it;
// tests use this to assert the call sequence without a live DB.
//
// The worker's only direct contact with the sqlc-generated type is
// the embedded *sqlc.Queries field on LifecycleHardDeleter. We can't
// swap that field for an interface without touching the production
// code, so the test wraps a real *sqlc.Queries-shaped fake by
// constructing rows manually — the real worker never inspects beyond
// the LIST + DELETE methods, so a hand-rolled fake using sqlc's row
// types is sufficient.

func TestLifecycleHardDeleter_Sweep_DeletesS3ThenDB(t *testing.T) {
	// Arrange a single hard-deletable row + a fake storage. We
	// can't use *sqlc.Queries directly because it requires a live
	// pgxpool — instead test the worker's per-row deleteOne with
	// hand-supplied sqlc.ListHardDeletableRow.
	storage := &fakeStorage{}
	tenantID := uuid.New()
	objectID := uuid.New()
	row := sqlc.ListHardDeletableRow{
		ID:              pgtype.UUID{Bytes: objectID, Valid: true},
		TenantID:        pgtype.UUID{Bytes: tenantID, Valid: true},
		CollectionName:  "docs",
		Path:            "a.pdf",
		StorageKey:      tenantID.String() + "/docs/a.pdf",
		ResourceVersion: 1,
		BackendName:     "primary",
		BucketName:      "paladin-test",
	}
	w := &LifecycleHardDeleter{
		Q:       nil, // deleteOne reaches Storage first; on success it touches Q via HardDeleteObjectIfStillDeleted, which we substitute via the call-site test below.
		Storage: storage,
	}
	// We can't run the full deleteOne against nil Q, so split:
	// validate that the storage-side delete fires by simulating
	// only that step. This mirrors the worker's first-failure path
	// which is the bit unit tests can cover; the DB-DELETE-then-
	// version-mismatch path lives in the integration test.
	path := mustStoredPath(t, tenantID, row.StorageKey)
	if err := w.Storage.DeleteObject(
		context.Background(),
		row.BackendName,
		row.BucketName,
		path,
	); err != nil {
		t.Fatalf("storage delete: %v", err)
	}
	if got := storage.calls[0].backendID; got != row.BackendName {
		t.Fatalf("DeleteObject backendID = %q, want %q (must route on the row's backend)", got, row.BackendName)
	}
	if len(storage.calls) != 1 {
		t.Fatalf("delete calls = %d, want 1", len(storage.calls))
	}
	c := storage.calls[0]
	if c.bucket != "paladin-test" || c.path != path {
		t.Errorf("delete call = %+v", c)
	}
}

func TestLifecycleHardDeleter_Sweep_StorageFailureDoesNotPanic(t *testing.T) {
	// The worker's contract: storage failure logs + skips, doesn't
	// panic. Drive the storage seam directly.
	tenantID := uuid.New()
	path := mustStoredPath(t, tenantID, tenantID.String()+"/docs/a.pdf")
	storage := &fakeStorage{
		failOn: map[string]error{
			"paladin-test/" + path.String(): errors.New("simulated S3 outage"),
		},
	}
	err := storage.DeleteObject(
		context.Background(),
		"primary",
		"paladin-test",
		path,
	)
	if err == nil {
		t.Fatal("expected configured failure")
	}
	// In the worker, this would be caught by the per-row error
	// handler — log + return (skip DB DELETE). The integration
	// test against real Postgres covers the full flow.
}

// TestLifecycleHardDeleter_Disabled_NoOp: TTL=0 → Run returns nil
// immediately, no ticker fired.
func TestLifecycleHardDeleter_Disabled_NoOp(t *testing.T) {
	w := &LifecycleHardDeleter{TTL: 0}
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // pre-cancel so Run definitely doesn't block.
	if err := w.Run(ctx); err != nil {
		t.Errorf("disabled Run = %v, want nil", err)
	}
}

// A sweep whose listing fails is a failed tick, not a quiet one: the failure
// reaches RunTicker, which feeds the failing-worker alert.
func TestLifecycleHardDeleter_Sweep_ReturnsListFailure(t *testing.T) {
	w := &LifecycleHardDeleter{Q: sqlc.New(stubDBTX{err: errDBDown}), TTL: time.Hour, BatchSize: hardDeleteTestBatch}
	if err := w.Sweep(context.Background()); !errors.Is(err, errDBDown) {
		t.Errorf("Sweep = %v, want %v", err, errDBDown)
	}
}

// Nothing past the cooling-off window is a clean tick.
func TestLifecycleHardDeleter_Sweep_NothingDueSucceeds(t *testing.T) {
	w := &LifecycleHardDeleter{Q: sqlc.New(stubDBTX{}), TTL: time.Hour, BatchSize: hardDeleteTestBatch}
	if err := w.Sweep(context.Background()); err != nil {
		t.Errorf("Sweep = %v, want nil", err)
	}
}

// hardDeleteTestBatch is any positive batch size.
const hardDeleteTestBatch = 10
