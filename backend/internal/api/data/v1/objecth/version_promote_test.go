package objecth

import (
	"context"
	"sync"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/bucketgate"
)

// fakeObjectRepo is a minimal Repository stand-in that only implements the
// methods the restores actually call. Other methods would panic
// if invoked — keeps the test honest about what we're exercising.
type fakeObjectRepo struct {
	meta BucketMeta
	err  error
}

func (f *fakeObjectRepo) LookupBucketMeta(_ context.Context, _ uuid.UUID, _ string, _ bucketgate.Access) (BucketMeta, error) {
	return f.meta, f.err
}

// All other methods unimplemented — tests never reach them.
func (*fakeObjectRepo) CreateObject(context.Context, CreateObjectArgs) (Object, error) {
	panic("not used")
}
func (*fakeObjectRepo) FindByName(context.Context, uuid.UUID, string, string) (Object, error) {
	panic("not used")
}
func (*fakeObjectRepo) FindByPath(context.Context, uuid.UUID, string, string) (Object, error) {
	panic("not used")
}
func (*fakeObjectRepo) UpdateMetadata(context.Context, UpdateMetadataArgs) (Object, error) {
	panic("not used")
}
func (*fakeObjectRepo) ListObjects(context.Context, ListObjectsArgs) ([]Object, string, error) {
	panic("not used")
}
func (*fakeObjectRepo) ListCommonPrefixes(context.Context, ListPrefixesArgs) ([]string, bool, error) {
	return nil, false, nil
}
func (*fakeObjectRepo) CountObjects(context.Context, CountObjectsArgs) (int64, bool, error) {
	panic("not used")
}
func (*fakeObjectRepo) ListDistinctTags(context.Context, uuid.UUID, string, string, int32, int32) (DistinctTagPage, error) {
	panic("not used")
}
func (*fakeObjectRepo) FindByIDs(context.Context, uuid.UUID, []uuid.UUID) ([]Object, error) {
	panic("not used")
}
func (*fakeObjectRepo) ObjectLock(context.Context, uuid.UUID, uuid.UUID) (ObjectLock, error) {
	// GetObject / LookupObject read this to populate Object.Lock, so it is no
	// longer an unreached method. Unlocked is the state every test that does
	// not say otherwise intends.
	return ObjectLock{}, nil
}

func (*fakeObjectRepo) VersionLocks(context.Context, uuid.UUID, uuid.UUID) ([]ObjectLock, error) {
	return nil, nil
}

// LookupBucket reports no binding, as for an unbound collection: the version
// RPCs' authorisation resolves it best-effort.
func (*fakeObjectRepo) LookupBucket(context.Context, uuid.UUID, string, bucketgate.Access) (string, string, error) {
	return "", "", nil
}
func (*fakeObjectRepo) UpdateMetadataTx(context.Context, pgx.Tx, UpdateMetadataArgs) (Object, error) {
	panic("not used")
}
func (*fakeObjectRepo) HardDeleteTx(context.Context, pgx.Tx, uuid.UUID, uuid.UUID, int64) error {
	panic("not used")
}
func (*fakeObjectRepo) HardDeleteWithBypassTx(context.Context, pgx.Tx, uuid.UUID, uuid.UUID, int64) error {
	panic("not used")
}
func (*fakeObjectRepo) RunInTx(context.Context, func(context.Context, pgx.Tx) error) error {
	panic("not used")
}

// Purge debt is a no-op in these fakes: the permanent-delete path is
// covered end-to-end in tests/integration/components, where a real pending_purges
// row is the assertion.
func (*fakeObjectRepo) EnqueuePurgeTx(context.Context, pgx.Tx, PurgeDebt) error { return nil }
func (*fakeObjectRepo) OweMigrationCopiesTx(context.Context, pgx.Tx, uuid.UUID, uuid.UUID) error {
	return nil
}
func (*fakeObjectRepo) SettlePurgeTx(context.Context, pgx.Tx, uuid.UUID) error { return nil }
func (*fakeObjectRepo) LiveCollision(context.Context, uuid.UUID, string, string) (bool, error) {
	panic("not used")
}

// fakeVersionRepo records inserts + current pointer flips for inspection.
// fixedList / fixedGet drive the read paths a test seeds.
type fakeVersionRepo struct {
	mu        sync.Mutex
	inserted  []ObjectVersion
	current   map[uuid.UUID]uuid.UUID
	fixedList []ObjectVersion
	fixedGet  map[uuid.UUID]ObjectVersion
	listErr   error
}

func newFakeVersionRepo() *fakeVersionRepo {
	return &fakeVersionRepo{current: map[uuid.UUID]uuid.UUID{}}
}
func (f *fakeVersionRepo) Insert(_ context.Context, v ObjectVersion) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inserted = append(f.inserted, v)
	return nil
}
func (f *fakeVersionRepo) Get(_ context.Context, id uuid.UUID) (ObjectVersion, error) {
	if v, ok := f.fixedGet[id]; ok {
		return v, nil
	}
	return ObjectVersion{}, ErrVersionNotFound
}
func (f *fakeVersionRepo) List(context.Context, uuid.UUID, int32, string) ([]ObjectVersion, string, error) {
	return f.fixedList, "", f.listErr
}
func (f *fakeVersionRepo) CurrentVersionID(_ context.Context, objectID uuid.UUID) (uuid.UUID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.current[objectID], nil
}
func (f *fakeVersionRepo) BytesVersionID(ctx context.Context, objectID uuid.UUID) (uuid.UUID, error) {
	return f.CurrentVersionID(ctx, objectID)
}

func (f *fakeVersionRepo) SetCurrentVersionID(_ context.Context, objectID, versionID uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.current[objectID] = versionID
	return nil
}

func (*fakeObjectRepo) TallyObjects(context.Context, TallyObjectsArgs) (ObjectTally, error) {
	return ObjectTally{}, nil
}
