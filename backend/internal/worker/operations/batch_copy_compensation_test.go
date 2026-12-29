package operations

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/batchh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/bucketgate"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/operationh"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
	"github.com/oleg-tkachuk/paladin/backend/internal/storage/storagepath"
)

// ─── fakes (only the methods copyOne touches do real work) ───────────────

type copyFakeRepo struct {
	created objecth.Object
	// args is what the last CreateObject was called with.
	args objecth.CreateObjectArgs
}

func (f *copyFakeRepo) CreateObject(_ context.Context, args objecth.CreateObjectArgs) (objecth.Object, error) {
	f.args = args
	return f.created, nil
}

// unused-by-copyOne Repository methods:
func (*copyFakeRepo) FindByName(context.Context, uuid.UUID, string, string) (objecth.Object, error) {
	panic("unused")
}
func (*copyFakeRepo) FindByIDs(context.Context, uuid.UUID, []uuid.UUID) ([]objecth.Object, error) {
	panic("unused")
}
func (*copyFakeRepo) ObjectLock(context.Context, uuid.UUID, uuid.UUID) (objecth.ObjectLock, error) {
	panic("unused")
}
func (*copyFakeRepo) VersionLocks(context.Context, uuid.UUID, uuid.UUID) ([]objecth.ObjectLock, error) {
	panic("unused")
}
func (*copyFakeRepo) FindByPath(context.Context, uuid.UUID, string, string) (objecth.Object, error) {
	panic("unused")
}
func (*copyFakeRepo) UpdateMetadata(context.Context, objecth.UpdateMetadataArgs) (objecth.Object, error) {
	panic("unused")
}
func (*copyFakeRepo) ListObjects(context.Context, objecth.ListObjectsArgs) ([]objecth.Object, string, error) {
	panic("unused")
}
func (*copyFakeRepo) ListCommonPrefixes(context.Context, objecth.ListPrefixesArgs) ([]string, bool, error) {
	return nil, false, nil
}
func (*copyFakeRepo) CountObjects(context.Context, objecth.CountObjectsArgs) (int64, bool, error) {
	panic("unused")
}
func (*copyFakeRepo) ListDistinctTags(context.Context, uuid.UUID, string, string, int32, int32) (objecth.DistinctTagPage, error) {
	panic("unused")
}
func (*copyFakeRepo) LookupBucket(context.Context, uuid.UUID, string, bucketgate.Access) (string, string, error) {
	panic("unused")
}
func (*copyFakeRepo) LookupBucketMeta(context.Context, uuid.UUID, string, bucketgate.Access) (objecth.BucketMeta, error) {
	panic("unused")
}
func (*copyFakeRepo) UpdateMetadataTx(context.Context, pgx.Tx, objecth.UpdateMetadataArgs) (objecth.Object, error) {
	panic("unused")
}
func (*copyFakeRepo) HardDeleteTx(context.Context, pgx.Tx, uuid.UUID, uuid.UUID, int64) error {
	panic("unused")
}
func (*copyFakeRepo) HardDeleteWithBypassTx(context.Context, pgx.Tx, uuid.UUID, uuid.UUID, int64) error {
	panic("unused")
}
func (*copyFakeRepo) RunInTx(context.Context, func(context.Context, pgx.Tx) error) error {
	panic("unused")
}

// Purge debt is a no-op in these fakes: the permanent-delete path is
// covered end-to-end in tests/integration/components, where a real pending_purges
// row is the assertion.
func (*copyFakeRepo) EnqueuePurgeTx(context.Context, pgx.Tx, objecth.PurgeDebt) error { return nil }
func (*copyFakeRepo) OweMigrationCopiesTx(context.Context, pgx.Tx, uuid.UUID, uuid.UUID) error {
	return nil
}
func (*copyFakeRepo) SettlePurgeTx(context.Context, pgx.Tx, uuid.UUID) error { return nil }
func (*copyFakeRepo) LiveCollision(context.Context, uuid.UUID, string, string) (bool, error) {
	panic("unused")
}

type copyFakeStorage struct {
	copyErr error
	// deleted records each DeleteObject's bucket and key.
	deleted []string
	// from and to record each CopyObject's source and destination.
	from, to []objecth.Location
}

func (f *copyFakeStorage) CopyObject(_ context.Context, src, dst objecth.Location) error {
	f.from = append(f.from, src)
	f.to = append(f.to, dst)
	return f.copyErr
}
func (*copyFakeStorage) PresignPut(context.Context, objecth.PresignPutArgs) (string, map[string]string, time.Time, error) {
	panic("unused")
}
func (*copyFakeStorage) PresignPost(context.Context, objecth.PresignPostArgs) (string, map[string]string, time.Time, error) {
	panic("unused")
}
func (*copyFakeStorage) PresignGet(context.Context, objecth.PresignGetArgs) (string, map[string]string, time.Time, error) {
	panic("unused")
}
func (*copyFakeStorage) Head(context.Context, string, string, storagepath.Path, string) (string, int64, string, string, error) {
	panic("unused")
}
func (f *copyFakeStorage) DeleteObject(_ context.Context, _ string, bucket string, path storagepath.Path) error {
	f.deleted = append(f.deleted, bucket+"|"+path.String())
	return nil
}

type copyFakeTransitioner struct {
	markFailedErr error
	markFailedHit bool
	promoteHit    bool
	promoteErr    error
	// placed is the placement the last promote named.
	placed *statemachine.Placement
}

func (f *copyFakeTransitioner) DiscardFailed(context.Context, uuid.UUID, statemachine.FailureReason) error {
	f.markFailedHit = true
	return f.markFailedErr
}
func (f *copyFakeTransitioner) PromoteToAvailableInTx(_ context.Context, _ uuid.UUID, placed *statemachine.Placement, _ string, _ int64, _, _ string, _ statemachine.Source, _ func(context.Context, pgx.Tx) error) (bool, error) {
	f.promoteHit = true
	f.placed = placed
	return f.promoteErr == nil, f.promoteErr
}
func (*copyFakeTransitioner) SoftDelete(context.Context, uuid.UUID, int64) error { panic("unused") }
func (*copyFakeTransitioner) Restore(context.Context, uuid.UUID) error           { panic("unused") }

// ─── tests ───────────────────────────────────────────────────────────────

// noAdoption has no live operations and adopts nothing; tests that reach
// adoption use their own.
type noAdoption struct{}

func (noAdoption) IsLive(context.Context, uuid.UUID) (bool, error) { return false, nil }
func (noAdoption) AdoptPending(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, uuid.UUID, time.Time) (bool, error) {
	return false, nil
}

func availableSrc() objecth.Object {
	return recorded(objecth.Object{ObjectID: uuid.New(), State: statemachine.StateAvailable, Key: "k",
		Stored: &objecth.BucketRef{BackendID: "be", Bucket: "src-bucket", State: bucketgate.State{Enabled: true, ProvisionState: bucketgate.ProvisionReady}}})
}

// Storage copy fails → compensate by DiscardFailed; the returned error names
// the storage failure and DiscardFailed is invoked, promote is NOT.
func TestCopyOneCompensatesOnStorageFailure(t *testing.T) {
	tr := &copyFakeTransitioner{}
	e := &BatchCopyExecutor{
		Objects:     &copyFakeRepo{created: objecth.Object{ObjectID: uuid.New()}},
		Storage:     &copyFakeStorage{copyErr: errors.New("s3 down")},
		Transitions: tr,
	}
	err := e.copyOne(context.Background(), copyJob{args: batchh.BatchCopyArgs{TenantID: uuid.New(), DstCollection: "dst"}, src: availableSrc(), dstKey: "k"})
	if err == nil || !strings.Contains(err.Error(), "storage copy") {
		t.Fatalf("want storage copy error, got %v", err)
	}
	if !tr.markFailedHit {
		t.Error("compensation DiscardFailed was not called")
	}
	if tr.promoteHit {
		t.Error("promote should not run after a failed copy")
	}
}

// Storage copy fails AND the compensating DiscardFailed also fails → the
// error must surface BOTH so the operator sees the orphaned PENDING row.
func TestCopyOneDoubleFailureSurfacesBoth(t *testing.T) {
	tr := &copyFakeTransitioner{markFailedErr: errors.New("mark failed too")}
	e := &BatchCopyExecutor{
		Objects:     &copyFakeRepo{created: objecth.Object{ObjectID: uuid.New()}},
		Storage:     &copyFakeStorage{copyErr: errors.New("s3 down")},
		Transitions: tr,
	}
	err := e.copyOne(context.Background(), copyJob{args: batchh.BatchCopyArgs{TenantID: uuid.New(), DstCollection: "dst"}, src: availableSrc(), dstKey: "k"})
	if err == nil {
		t.Fatal("want error")
	}
	if !strings.Contains(err.Error(), "s3 down") || !strings.Contains(err.Error(), "compensation also failed") {
		t.Errorf("error should name both failures, got %v", err)
	}
}

// A copy executor wired without a PENDING lifetime used to fall back to a
// hard-coded 15 minutes; it now refuses, because the value has exactly one
// source — limits.presign.put_ttl — and a silent default hid a missing wire.
func TestExecuteRefusesWithoutPendingTTL(t *testing.T) {
	e := &BatchCopyExecutor{
		Objects:     &copyFakeRepo{},
		Storage:     &copyFakeStorage{},
		Transitions: &copyFakeTransitioner{},
		Pending:     noAdoption{}, Operations: noAdoption{},
	}
	_, err := e.Execute(context.Background(), operationh.Operation{})
	if err == nil || !strings.Contains(err.Error(), "PendingTTL") {
		t.Fatalf("want PendingTTL error, got %v", err)
	}
}

func (*copyFakeStorage) PublicURL(context.Context, string, string, string, storagepath.Path) (string, error) {
	return "", nil
}

func (*copyFakeRepo) TallyObjects(context.Context, objecth.TallyObjectsArgs) (objecth.ObjectTally, error) {
	return objecth.ObjectTally{}, nil
}

// A destination key that is not canonical — a prefix joined to a source key
// from before the key contract — fails that item before any row or byte is
// written: CreateObject would panic on the nil repository.
func TestCopyOneRefusesANonCanonicalDestinationKey(t *testing.T) {
	e := &BatchCopyExecutor{}
	// A prefix the submit admitted, joined to a source key, can still run past
	// the key length limit; that item fails, not the store's write.
	overLong := "backup/" + strings.Repeat("k", storagepath.MaxKeyBytes)
	for _, key := range []string{"backup//k", "backup/../k", "k/", overLong} {
		err := e.copyOne(context.Background(), copyJob{args: batchh.BatchCopyArgs{TenantID: uuid.New(), DstCollection: "dst"}, src: availableSrc(), dstKey: key})
		if !errors.Is(err, storagepath.ErrNotCanonical) {
			t.Errorf("dstKey %q: err = %v, want a key refusal", key, err)
		}
	}
}

// A batch copy reads each source where its row places the bytes (ADR-0051),
// whatever the source collection is bound to now; a source placed nowhere
// is refused without a copy.
func TestCopyOneReadsTheSourcesPlacement(t *testing.T) {
	st := &copyFakeStorage{}
	e := &BatchCopyExecutor{Objects: &copyFakeRepo{created: objecth.Object{ObjectID: uuid.New()}}, Storage: st, Transitions: &copyFakeTransitioner{}}
	src := availableSrc()
	src.Stored = &objecth.BucketRef{BackendID: "be-old", Bucket: "old", State: bucketgate.State{Enabled: true, ProvisionState: bucketgate.ProvisionReady}}
	if err := e.copyOne(context.Background(), copyJob{args: batchh.BatchCopyArgs{TenantID: uuid.New(), DstCollection: "dst"}, src: src, dstKey: "k"}); err != nil {
		t.Fatalf("copyOne: %v", err)
	}
	if len(st.from) != 1 || st.from[0].BackendID != "be-old" || st.from[0].Bucket != "old" {
		t.Fatalf("copied from %+v, want be-old/old, where the source's bytes are", st.from)
	}

	unplaced := availableSrc()
	unplaced.Stored = nil
	st = &copyFakeStorage{}
	e.Storage = st
	err := e.copyOne(context.Background(), copyJob{args: batchh.BatchCopyArgs{TenantID: uuid.New(), DstCollection: "dst"}, src: unplaced, dstKey: "k"})
	if !errors.Is(err, objecth.ErrNotStored) || len(st.from) != 0 {
		t.Fatalf("a source placed nowhere: err = %v after %d copies, want ErrNotStored and none", err, len(st.from))
	}
}

// A copy is promoted where it was written, the destination's bucket, and
// settles its anchor with the promote: no URL of the row can write the key
// again (ADR-0051).
func TestCopyOnePromotesInTheDestinationSettled(t *testing.T) {
	tr := &copyFakeTransitioner{}
	e := &BatchCopyExecutor{Objects: &copyFakeRepo{created: objecth.Object{ObjectID: uuid.New()}}, Storage: &copyFakeStorage{}, Transitions: tr}
	job := copyJob{args: batchh.BatchCopyArgs{TenantID: uuid.New(), DstCollection: "dst"}, src: availableSrc(), dstKey: "k",
		to: objecth.Location{BackendID: "be-1", Bucket: "shared", Collection: "dst", Key: "k"}}
	if err := e.fill(context.Background(), job, uuid.New()); err != nil {
		t.Fatalf("fill: %v", err)
	}
	if want := (statemachine.Placement{BackendID: "be-1", Bucket: "shared", Settled: true}); tr.placed == nil || *tr.placed != want {
		t.Errorf("promoted in %+v, want the destination's bucket, settled %+v", tr.placed, want)
	}
}
