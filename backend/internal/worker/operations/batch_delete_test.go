package operations

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"uuid"

	"github.com/jackc/pgx/v5"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/batchh"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/bucketgate"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/operationh"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
)

// Covers the BatchDelete executor's contract: partial success (one bad object
// must not sink the batch), the tenant-mismatch defence, and the fresh
// resource_version handed to the optimistic-concurrency check.

// ─── fakes ─────────────────────────────────────────────────────────────────

// lookupRepo implements just the read half of object.Repository that the batch
// executors use; the rest is embedded so an unexpected call panics.
type lookupRepo struct {
	objecth.Repository
	objs []objecth.Object
	err  error

	gotTenant uuid.UUID
	gotIDs    []uuid.UUID

	// bucketState is the state the collection's bucket is in when an
	// executor asks the bucket gate; nil is a bucket open to every access.
	// lookupErr fails that lookup as an unreachable store would.
	bucketState *bucketgate.State
	lookupErr   error
	// gotAccess is every access the gate was asked about.
	gotAccess []bucketgate.Access
}

func (r *lookupRepo) LookupBucket(_ context.Context, _ uuid.UUID, _ string, access bucketgate.Access) (string, string, error) {
	r.gotAccess = append(r.gotAccess, access)
	if r.lookupErr != nil {
		return "", "", r.lookupErr
	}
	if r.bucketState != nil {
		if err := bucketgate.Check(access, *r.bucketState); err != nil {
			return "", "", err
		}
	}
	return testBackend, testBucket, nil
}

func (r *lookupRepo) FindByIDs(_ context.Context, tenantID uuid.UUID, ids []uuid.UUID) ([]objecth.Object, error) {
	r.gotTenant, r.gotIDs = tenantID, ids
	return r.objs, r.err
}

type fakeTransitions struct {
	Transitioner
	softErrs map[uuid.UUID]error
	softArgs map[uuid.UUID]int64
	restored map[uuid.UUID]bool
	restErrs map[uuid.UUID]error
}

func newFakeTransitions() *fakeTransitions {
	return &fakeTransitions{
		softErrs: map[uuid.UUID]error{},
		softArgs: map[uuid.UUID]int64{},
		restored: map[uuid.UUID]bool{},
		restErrs: map[uuid.UUID]error{},
	}
}

func (f *fakeTransitions) SoftDeleteInTx(_ context.Context, id uuid.UUID, rv int64, _ func(context.Context, pgx.Tx) error) error {
	f.softArgs[id] = rv
	return f.softErrs[id]
}

func (f *fakeTransitions) RestoreInTx(_ context.Context, id uuid.UUID, _ func(context.Context, pgx.Tx) error) error {
	f.restored[id] = true
	return f.restErrs[id]
}

func (f *fakeTransitions) DiscardFailed(context.Context, uuid.UUID, statemachine.FailureReason) error {
	return nil
}

func (f *fakeTransitions) PromoteToAvailableInTx(context.Context, uuid.UUID, *statemachine.Placement, string, int64, string, string, statemachine.Source, func(context.Context, pgx.Tx) error) (bool, error) {
	return false, nil
}

func mkOp(t *testing.T, tenantID uuid.UUID, args any) operationh.Operation {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("marshal metadata: %v", err)
	}
	return operationh.Operation{TenantID: tenantID, Metadata: raw}
}

func decodeDeleteResp(t *testing.T, body []byte) BatchDeleteResponse {
	t.Helper()
	var resp BatchDeleteResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return resp
}

// ─── dependency + metadata validation ──────────────────────────────────────

func TestBatchDeleteRequiresDependencies(t *testing.T) {
	tenant := uuid.New()
	op := mkOp(t, tenant, batchh.BatchDeleteArgs{TenantID: tenant, Collection: "k", ObjectIDs: []uuid.UUID{uuid.New()}})

	for name, e := range map[string]*BatchDeleteExecutor{
		"no repo":        {Transitions: newFakeTransitions()},
		"no transitions": {Objects: &lookupRepo{}},
		"neither":        {},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := e.Execute(context.Background(), op); err == nil {
				t.Error("want a wiring error")
			}
		})
	}
}

func TestBatchDeleteRejectsBadMetadata(t *testing.T) {
	tenant := uuid.New()
	e := &BatchDeleteExecutor{Objects: &lookupRepo{}, Transitions: newFakeTransitions()}

	t.Run("undecodable", func(t *testing.T) {
		op := operationh.Operation{TenantID: tenant, Metadata: []byte("not-json")}
		if _, err := e.Execute(context.Background(), op); err == nil {
			t.Error("want a decode error")
		}
	})

	for name, args := range map[string]batchh.BatchDeleteArgs{
		"no tenant":     {Collection: "k", ObjectIDs: []uuid.UUID{uuid.New()}},
		"no object key": {TenantID: tenant, ObjectIDs: []uuid.UUID{uuid.New()}},
		"no ids":        {TenantID: tenant, Collection: "k"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := e.Execute(context.Background(), mkOp(t, tenant, args)); err == nil {
				t.Error("want a validation error")
			}
		})
	}
}

// The handler stamps the tenant from the auth context AND embeds it in
// metadata; a disagreement means the row was tampered with, so the executor
// must refuse rather than act on the metadata's tenant.
func TestBatchDeleteRefusesTenantMismatch(t *testing.T) {
	opTenant, metaTenant := uuid.New(), uuid.New()
	repo := &lookupRepo{}
	e := &BatchDeleteExecutor{Objects: repo, Transitions: newFakeTransitions()}

	op := mkOp(t, opTenant, batchh.BatchDeleteArgs{
		TenantID: metaTenant, Collection: "k", ObjectIDs: []uuid.UUID{uuid.New()},
	})

	_, err := e.Execute(context.Background(), op)
	if err == nil {
		t.Fatal("want a tenant-mismatch error")
	}
	if repo.gotIDs != nil {
		t.Error("a tampered row must not reach the repository")
	}
}

// ─── happy path + partial success ──────────────────────────────────────────

func TestBatchDeleteSucceeds(t *testing.T) {
	tenant := uuid.New()
	id1, id2 := uuid.New(), uuid.New()
	repo := &lookupRepo{objs: []objecth.Object{
		{ObjectID: id1, Collection: "k", ResourceVersion: 3, State: statemachine.StateAvailable},
		{ObjectID: id2, Collection: "k", ResourceVersion: 7, State: statemachine.StateAvailable},
	}}
	tr := newFakeTransitions()
	e := &BatchDeleteExecutor{Objects: repo, Transitions: tr}

	body, err := e.Execute(context.Background(), mkOp(t, tenant, batchh.BatchDeleteArgs{
		TenantID: tenant, Collection: "k", ObjectIDs: []uuid.UUID{id1, id2},
	}))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}

	resp := decodeDeleteResp(t, body)
	if resp.Total != 2 || resp.Succeeded != 2 || resp.Failed != 0 {
		t.Errorf("counts = %+v", resp)
	}
	// Each row's CURRENT version must reach SoftDelete, or a concurrent update
	// would be silently overwritten instead of surfacing as a mismatch.
	if tr.softArgs[id1] != 3 || tr.softArgs[id2] != 7 {
		t.Errorf("resource versions = %v", tr.softArgs)
	}
	// The read phase must be ONE batched query for the whole id list.
	if len(repo.gotIDs) != 2 || repo.gotTenant != tenant {
		t.Errorf("lookup args = %v / %v", repo.gotTenant, repo.gotIDs)
	}
}

// The batch was authorised for its collection, and ids are tenant-wide: an
// object of another collection named in it must be left alone and reported as
// not found, like an id that does not exist.
func TestBatchDeleteLeavesOtherCollectionsAlone(t *testing.T) {
	tenant := uuid.New()
	inside, outside := uuid.New(), uuid.New()
	repo := &lookupRepo{objs: []objecth.Object{
		{ObjectID: inside, Collection: "k", ResourceVersion: 1, State: statemachine.StateAvailable},
		{ObjectID: outside, Collection: "other", ResourceVersion: 1, State: statemachine.StateAvailable},
	}}
	tr := newFakeTransitions()
	e := &BatchDeleteExecutor{Objects: repo, Transitions: tr}

	body, err := e.Execute(context.Background(), mkOp(t, tenant, batchh.BatchDeleteArgs{
		TenantID: tenant, Collection: "k", ObjectIDs: []uuid.UUID{inside, outside},
	}))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if _, touched := tr.softArgs[outside]; touched {
		t.Fatal("an object of another collection was deleted")
	}
	resp := decodeDeleteResp(t, body)
	if resp.Succeeded != 1 || len(resp.Failures) != 1 ||
		resp.Failures[0].ObjectID != outside.String() || resp.Failures[0].Reason != "not found" {
		t.Errorf("resp = %+v", resp)
	}
}

// Partial success is the batch contract: a missing id is reported per-object,
// not raised as a batch-level error.
func TestBatchDeleteReportsMissingObjects(t *testing.T) {
	tenant := uuid.New()
	present, missing := uuid.New(), uuid.New()
	repo := &lookupRepo{objs: []objecth.Object{{ObjectID: present, Collection: "k", ResourceVersion: 1, State: statemachine.StateAvailable}}}
	e := &BatchDeleteExecutor{Objects: repo, Transitions: newFakeTransitions()}

	body, err := e.Execute(context.Background(), mkOp(t, tenant, batchh.BatchDeleteArgs{
		TenantID: tenant, Collection: "k", ObjectIDs: []uuid.UUID{present, missing},
	}))
	if err != nil {
		t.Fatalf("a missing object must not fail the batch: %v", err)
	}

	resp := decodeDeleteResp(t, body)
	if resp.Succeeded != 1 || resp.Failed != 1 {
		t.Errorf("counts = %+v", resp)
	}
	if len(resp.Failures) != 1 || resp.Failures[0].ObjectID != missing.String() {
		t.Fatalf("failures = %+v", resp.Failures)
	}
	// The reason is what lets a client retry just the failures.
	if resp.Failures[0].Reason != "not found" {
		t.Errorf("reason = %q", resp.Failures[0].Reason)
	}
}

func TestBatchDeleteReportsTransitionFailures(t *testing.T) {
	tenant := uuid.New()
	ok, bad := uuid.New(), uuid.New()
	repo := &lookupRepo{objs: []objecth.Object{
		{ObjectID: ok, Collection: "k", ResourceVersion: 1, State: statemachine.StateAvailable}, {ObjectID: bad, Collection: "k", ResourceVersion: 1, State: statemachine.StateAvailable},
	}}
	tr := newFakeTransitions()
	tr.softErrs[bad] = statemachine.ErrConflict
	e := &BatchDeleteExecutor{Objects: repo, Transitions: tr}

	body, err := e.Execute(context.Background(), mkOp(t, tenant, batchh.BatchDeleteArgs{
		TenantID: tenant, Collection: "k", ObjectIDs: []uuid.UUID{ok, bad},
	}))
	if err != nil {
		t.Fatalf("a per-object failure must not fail the batch: %v", err)
	}

	resp := decodeDeleteResp(t, body)
	if resp.Succeeded != 1 || resp.Failed != 1 {
		t.Errorf("counts = %+v", resp)
	}
	if len(resp.Failures) != 1 || resp.Failures[0].ObjectID != bad.String() {
		t.Fatalf("failures = %+v", resp.Failures)
	}
	if resp.Failures[0].Reason == "" {
		t.Error("the underlying reason must be surfaced")
	}
}

// A lookup failure is batch-level: nothing can be attempted, so it must be
// raised rather than reported as N per-object failures.
func TestBatchDeleteLookupErrorFailsTheBatch(t *testing.T) {
	tenant := uuid.New()
	repo := &lookupRepo{err: errors.New("db down")}
	e := &BatchDeleteExecutor{Objects: repo, Transitions: newFakeTransitions()}

	_, err := e.Execute(context.Background(), mkOp(t, tenant, batchh.BatchDeleteArgs{
		TenantID: tenant, Collection: "k", ObjectIDs: []uuid.UUID{uuid.New()},
	}))
	if err == nil {
		t.Fatal("want the lookup error")
	}
}

// A worker shutting down mid-batch must stop and surface the cancellation;
// rows already deleted stay committed.
func TestBatchDeleteHonoursContextCancellation(t *testing.T) {
	tenant := uuid.New()
	id := uuid.New()
	repo := &lookupRepo{objs: []objecth.Object{{ObjectID: id, Collection: "k", ResourceVersion: 1, State: statemachine.StateAvailable}}}
	e := &BatchDeleteExecutor{Objects: repo, Transitions: newFakeTransitions()}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := e.Execute(ctx, mkOp(t, tenant, batchh.BatchDeleteArgs{
		TenantID: tenant, Collection: "k", ObjectIDs: []uuid.UUID{id},
	}))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
}

// ─── findByIDs ─────────────────────────────────────────────────────────────

func TestFindByIDsIndexesByID(t *testing.T) {
	id1, id2 := uuid.New(), uuid.New()
	repo := &lookupRepo{objs: []objecth.Object{
		{ObjectID: id1, Collection: "k", Key: "a"}, {ObjectID: id2, Collection: "k", Key: "b"},
	}}

	got, err := findByIDs(context.Background(), repo, uuid.New(), "k", []uuid.UUID{id1, id2})
	if err != nil {
		t.Fatalf("findByIDs: %v", err)
	}
	if len(got) != 2 || got[id1].Key != "a" || got[id2].Key != "b" {
		t.Errorf("index = %+v", got)
	}
}

// Ids the repository did not return must simply be absent, which is how
// callers detect "not found" without a second query.
func TestFindByIDsOmitsMissing(t *testing.T) {
	present, missing := uuid.New(), uuid.New()
	repo := &lookupRepo{objs: []objecth.Object{{ObjectID: present, Collection: "k"}}}

	got, err := findByIDs(context.Background(), repo, uuid.New(), "k", []uuid.UUID{present, missing})
	if err != nil {
		t.Fatalf("findByIDs: %v", err)
	}
	if _, ok := got[missing]; ok {
		t.Error("a missing id must not appear in the index")
	}
}

func TestFindByIDsPropagatesError(t *testing.T) {
	boom := errors.New("db down")
	if _, err := findByIDs(context.Background(), &lookupRepo{err: boom}, uuid.New(), "k", nil); !errors.Is(err, boom) {
		t.Fatalf("want the repo error, got %v", err)
	}
}

// An id is unique across the tenant, so the repository finds it whatever
// collection it is in. The batch was authorised for its own collection only:
// an object from another one must read as not found.
func TestFindByIDsOmitsOtherCollections(t *testing.T) {
	inside, outside := uuid.New(), uuid.New()
	repo := &lookupRepo{objs: []objecth.Object{
		{ObjectID: inside, Collection: "k"}, {ObjectID: outside, Collection: "other"},
	}}

	got, err := findByIDs(context.Background(), repo, uuid.New(), "k", []uuid.UUID{inside, outside})
	if err != nil {
		t.Fatalf("findByIDs: %v", err)
	}
	if _, ok := got[inside]; !ok {
		t.Error("the object in the batch's collection is missing")
	}
	if _, ok := got[outside]; ok {
		t.Error("an object from another collection is in the batch")
	}
}

// ─── BatchRestore ──────────────────────────────────────────────────────────

func decodeRestoreResp(t *testing.T, body []byte) BatchRestoreResponse {
	t.Helper()
	var resp BatchRestoreResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return resp
}

func TestBatchRestoreSucceeds(t *testing.T) {
	tenant := uuid.New()
	id1, id2 := uuid.New(), uuid.New()
	repo := &lookupRepo{objs: []objecth.Object{{ObjectID: id1, Collection: "k"}, {ObjectID: id2, Collection: "k"}}}
	tr := newFakeTransitions()
	e := &BatchRestoreExecutor{Objects: repo, Transitions: tr}

	body, err := e.Execute(context.Background(), mkOp(t, tenant, batchh.BatchRestoreObjectsArgs{
		TenantID: tenant, Collection: "k", ObjectIDs: []uuid.UUID{id1, id2},
	}))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	resp := decodeRestoreResp(t, body)
	if resp.Total != 2 || resp.Succeeded != 2 || resp.Failed != 0 {
		t.Errorf("counts = %+v", resp)
	}
	if !tr.restored[id1] || !tr.restored[id2] {
		t.Errorf("both objects must be restored, got %v", tr.restored)
	}
}

func TestBatchRestorePartialSuccess(t *testing.T) {
	tenant := uuid.New()
	ok, bad, missing := uuid.New(), uuid.New(), uuid.New()
	repo := &lookupRepo{objs: []objecth.Object{{ObjectID: ok, Collection: "k"}, {ObjectID: bad, Collection: "k"}}}
	tr := newFakeTransitions()
	tr.restErrs[bad] = statemachine.ErrNotFound
	e := &BatchRestoreExecutor{Objects: repo, Transitions: tr}

	body, err := e.Execute(context.Background(), mkOp(t, tenant, batchh.BatchRestoreObjectsArgs{
		TenantID: tenant, Collection: "k", ObjectIDs: []uuid.UUID{ok, bad, missing},
	}))
	if err != nil {
		t.Fatalf("partial failures must not sink the batch: %v", err)
	}
	resp := decodeRestoreResp(t, body)
	if resp.Total != 3 || resp.Succeeded != 1 || resp.Failed != 2 {
		t.Errorf("counts = %+v", resp)
	}
}

func TestBatchRestoreValidatesMetadata(t *testing.T) {
	tenant := uuid.New()
	e := &BatchRestoreExecutor{Objects: &lookupRepo{}, Transitions: newFakeTransitions()}

	t.Run("tenant mismatch", func(t *testing.T) {
		op := mkOp(t, tenant, batchh.BatchRestoreObjectsArgs{
			TenantID: uuid.New(), Collection: "k", ObjectIDs: []uuid.UUID{uuid.New()},
		})
		if _, err := e.Execute(context.Background(), op); err == nil {
			t.Error("want a tenant-mismatch error")
		}
	})
	t.Run("missing dependencies", func(t *testing.T) {
		bare := &BatchRestoreExecutor{}
		op := mkOp(t, tenant, batchh.BatchRestoreObjectsArgs{
			TenantID: tenant, Collection: "k", ObjectIDs: []uuid.UUID{uuid.New()},
		})
		if _, err := bare.Execute(context.Background(), op); err == nil {
			t.Error("want a wiring error")
		}
	})
	t.Run("undecodable metadata", func(t *testing.T) {
		op := operationh.Operation{TenantID: tenant, Metadata: []byte("{")}
		if _, err := e.Execute(context.Background(), op); err == nil {
			t.Error("want a decode error")
		}
	})
}

// ─── BatchUpdateTags ───────────────────────────────────────────────────────

// tagRepo adds the write half used by the update-tags executor.
type tagRepo struct {
	lookupRepo
	updErrs map[uuid.UUID]error
	updArgs []objecth.UpdateMetadataArgs
}

func (r *tagRepo) UpdateMetadataTx(_ context.Context, _ pgx.Tx, args objecth.UpdateMetadataArgs) (objecth.Object, error) {
	r.updArgs = append(r.updArgs, args)
	if err := r.updErrs[args.ObjectID]; err != nil {
		return objecth.Object{}, err
	}
	return objecth.Object{ObjectID: args.ObjectID}, nil
}

// RunInTx runs fn on no transaction: the fakes write nothing on it.
func (*tagRepo) RunInTx(ctx context.Context, fn func(context.Context, pgx.Tx) error) error {
	return fn(ctx, nil)
}

func decodeTagsResp(t *testing.T, body []byte) BatchUpdateTagsResponse {
	t.Helper()
	var resp BatchUpdateTagsResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return resp
}

func TestBatchUpdateTagsSucceeds(t *testing.T) {
	tenant := uuid.New()
	id := uuid.New()
	repo := &tagRepo{
		lookupRepo: lookupRepo{objs: []objecth.Object{available(id, 5)}},
		updErrs:    map[uuid.UUID]error{},
	}
	e := &BatchUpdateTagsExecutor{Objects: repo}

	body, err := e.Execute(context.Background(), mkOp(t, tenant, batchh.BatchUpdateTagsArgs{
		TenantID: tenant, Collection: "k", ObjectIDs: []uuid.UUID{id},
		Tags: map[string]string{"env": "prod"},
	}))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	resp := decodeTagsResp(t, body)
	if resp.Total != 1 || resp.Succeeded != 1 {
		t.Errorf("counts = %+v", resp)
	}
	if len(repo.updArgs) != 1 {
		t.Fatalf("want one update, got %d", len(repo.updArgs))
	}
	// The supplied map REPLACES the existing tags, and the row's current
	// version drives the optimistic-concurrency check.
	if repo.updArgs[0].Tags["env"] != "prod" {
		t.Errorf("tags = %v", repo.updArgs[0].Tags)
	}
	if repo.updArgs[0].ResourceVersion != 5 {
		t.Errorf("ResourceVersion = %d, want the row's current 5", repo.updArgs[0].ResourceVersion)
	}
	// Only the tags field may be touched — a wider mask would blank metadata
	// the caller never asked to change.
	if len(repo.updArgs[0].UpdatedFields) != 1 || repo.updArgs[0].UpdatedFields[0] != "tags" {
		t.Errorf("UpdatedFields = %v, want [tags]", repo.updArgs[0].UpdatedFields)
	}
}

func TestBatchUpdateTagsPartialSuccess(t *testing.T) {
	tenant := uuid.New()
	ok, bad, missing := uuid.New(), uuid.New(), uuid.New()
	repo := &tagRepo{
		lookupRepo: lookupRepo{objs: []objecth.Object{available(ok, 0), available(bad, 0)}},
		updErrs:    map[uuid.UUID]error{bad: objecth.ErrVersionMismatch},
	}
	e := &BatchUpdateTagsExecutor{Objects: repo}

	body, err := e.Execute(context.Background(), mkOp(t, tenant, batchh.BatchUpdateTagsArgs{
		TenantID: tenant, Collection: "k", ObjectIDs: []uuid.UUID{ok, bad, missing},
		Tags: map[string]string{"a": "1"},
	}))
	if err != nil {
		t.Fatalf("partial failures must not sink the batch: %v", err)
	}
	resp := decodeTagsResp(t, body)
	if resp.Total != 3 || resp.Succeeded != 1 || resp.Failed != 2 {
		t.Errorf("counts = %+v", resp)
	}
	if len(resp.Failures) != 2 {
		t.Errorf("failures = %+v", resp.Failures)
	}
}

func TestBatchUpdateTagsValidatesMetadata(t *testing.T) {
	tenant := uuid.New()
	e := &BatchUpdateTagsExecutor{Objects: &tagRepo{updErrs: map[uuid.UUID]error{}}}

	t.Run("tenant mismatch", func(t *testing.T) {
		op := mkOp(t, tenant, batchh.BatchUpdateTagsArgs{
			TenantID: uuid.New(), Collection: "k", ObjectIDs: []uuid.UUID{uuid.New()},
		})
		if _, err := e.Execute(context.Background(), op); err == nil {
			t.Error("want a tenant-mismatch error")
		}
	})
	t.Run("missing dependency", func(t *testing.T) {
		op := mkOp(t, tenant, batchh.BatchUpdateTagsArgs{
			TenantID: tenant, Collection: "k", ObjectIDs: []uuid.UUID{uuid.New()},
		})
		if _, err := (&BatchUpdateTagsExecutor{}).Execute(context.Background(), op); err == nil {
			t.Error("want a wiring error")
		}
	})
}

// ─── permanent delete ──────────────────────────────────────────────────────

// BatchDelete used to refuse permanent=true at the shim, because the executor
// could only soft-delete and answering "erased" over a soft delete is the one
// outcome worse than refusing. It hard-deletes now, through the SAME
// object.Handler.PermanentDelete the DeleteObject RPC calls, so what these
// tests pin is the routing and the failure contract — the ordering, the purge
// debt and the lock rules are the shared method's own and are tested there.

// fakeErasures answers ErasedIDs from a fixed set and records what it was
// asked.
type fakeErasures struct {
	erased   map[uuid.UUID]bool
	err      error
	askedFor []uuid.UUID
	asked    bool
}

func (f *fakeErasures) ErasedIDs(_ context.Context, _ uuid.UUID, _ string, ids []uuid.UUID) (map[uuid.UUID]bool, error) {
	f.asked, f.askedFor = true, ids
	return f.erased, f.err
}

// noErasures has no tombstones.
type noErasures struct{}

func (noErasures) ErasedIDs(context.Context, uuid.UUID, string, []uuid.UUID) (map[uuid.UUID]bool, error) {
	return nil, nil
}

type fakePermanentDeleter struct {
	calls  []uuid.UUID
	rvs    map[uuid.UUID]int64
	bypass []bool
	errs   map[uuid.UUID]error
}

func newFakePermanentDeleter() *fakePermanentDeleter {
	return &fakePermanentDeleter{rvs: map[uuid.UUID]int64{}, errs: map[uuid.UUID]error{}}
}

func (f *fakePermanentDeleter) PermanentDelete(_ context.Context, _ uuid.UUID, obj objecth.Object, rv int64, bypass bool) error {
	f.calls = append(f.calls, obj.ObjectID)
	f.rvs[obj.ObjectID] = rv
	f.bypass = append(f.bypass, bypass)
	return f.errs[obj.ObjectID]
}

func TestBatchDeletePermanentHardDeletesEachObject(t *testing.T) {
	tenant := uuid.New()
	id1, id2 := uuid.New(), uuid.New()
	repo := &lookupRepo{objs: []objecth.Object{
		{ObjectID: id1, Collection: "k", ResourceVersion: 3, State: statemachine.StateAvailable},
		{ObjectID: id2, Collection: "k", ResourceVersion: 7, State: statemachine.StateAvailable},
	}}
	tr := newFakeTransitions()
	pd := newFakePermanentDeleter()
	e := &BatchDeleteExecutor{Objects: repo, Transitions: tr, Permanent: pd, Erasures: noErasures{}}

	body, err := e.Execute(context.Background(), mkOp(t, tenant, batchh.BatchDeleteArgs{
		TenantID: tenant, Collection: "k", ObjectIDs: []uuid.UUID{id1, id2}, Permanent: true,
	}))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if resp := decodeDeleteResp(t, body); resp.Succeeded != 2 || resp.Failed != 0 {
		t.Errorf("counts = %+v", resp)
	}
	if len(pd.calls) != 2 {
		t.Fatalf("hard-deleted %d objects, want 2", len(pd.calls))
	}
	if len(tr.softArgs) != 0 {
		t.Error("soft-deleted something on a permanent batch — the caller would be told its erasure succeeded while the objects sit in the trash")
	}
	// The same fresh resource_version the soft path uses, so a concurrent
	// update surfaces as a mismatch rather than being overwritten.
	if pd.rvs[id1] != 3 || pd.rvs[id2] != 7 {
		t.Errorf("resource versions = %v", pd.rvs)
	}
	for _, b := range pd.bypass {
		if b {
			t.Error("bypassed governance retention — the worker has no principal to check the role against")
		}
	}
}

func TestBatchDeletePermanentReportsALockedObjectAndKeepsGoing(t *testing.T) {
	// A compliance-locked object is exactly the per-object failure the batch
	// contract exists for: it must not sink the other 9,999.
	tenant := uuid.New()
	locked, free := uuid.New(), uuid.New()
	repo := &lookupRepo{objs: []objecth.Object{
		{ObjectID: locked, Collection: "k", ResourceVersion: 1, State: statemachine.StateAvailable},
		{ObjectID: free, Collection: "k", ResourceVersion: 1, State: statemachine.StateAvailable},
	}}
	pd := newFakePermanentDeleter()
	pd.errs[locked] = errors.New("cannot delete: compliance retention until 2030-01-01")
	e := &BatchDeleteExecutor{Objects: repo, Transitions: newFakeTransitions(), Permanent: pd, Erasures: noErasures{}}

	body, err := e.Execute(context.Background(), mkOp(t, tenant, batchh.BatchDeleteArgs{
		TenantID: tenant, Collection: "k", ObjectIDs: []uuid.UUID{locked, free}, Permanent: true,
	}))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	resp := decodeDeleteResp(t, body)
	if resp.Succeeded != 1 || resp.Failed != 1 {
		t.Fatalf("counts = %+v, want one of each", resp)
	}
	if len(resp.Failures) != 1 || resp.Failures[0].ObjectID != locked.String() {
		t.Fatalf("failures = %+v, want the locked object named", resp.Failures)
	}
	if !strings.Contains(resp.Failures[0].Reason, "compliance retention") {
		t.Errorf("reason = %q, want the lock's own explanation", resp.Failures[0].Reason)
	}
}

func TestBatchDeletePermanentFailsTheBatchWithNoDeleterWired(t *testing.T) {
	// Falling back to a soft delete here is the exact lie the Unimplemented
	// guard used to prevent. A misconfigured worker must fail loudly.
	tenant := uuid.New()
	id := uuid.New()
	repo := &lookupRepo{objs: []objecth.Object{{ObjectID: id, Collection: "k", ResourceVersion: 1, State: statemachine.StateAvailable}}}
	tr := newFakeTransitions()
	e := &BatchDeleteExecutor{Objects: repo, Transitions: tr}

	_, err := e.Execute(context.Background(), mkOp(t, tenant, batchh.BatchDeleteArgs{
		TenantID: tenant, Collection: "k", ObjectIDs: []uuid.UUID{id}, Permanent: true,
	}))
	if err == nil {
		t.Fatal("a permanent batch with no deleter wired was accepted")
	}
	if len(tr.softArgs) != 0 {
		t.Error("soft-deleted instead of failing")
	}
}

func TestBatchDeleteDefaultsToSoftWhenPermanentIsUnset(t *testing.T) {
	tenant := uuid.New()
	id := uuid.New()
	repo := &lookupRepo{objs: []objecth.Object{{ObjectID: id, Collection: "k", ResourceVersion: 2, State: statemachine.StateAvailable}}}
	tr := newFakeTransitions()
	pd := newFakePermanentDeleter()
	e := &BatchDeleteExecutor{Objects: repo, Transitions: tr, Permanent: pd, Erasures: noErasures{}}

	if _, err := e.Execute(context.Background(), mkOp(t, tenant, batchh.BatchDeleteArgs{
		TenantID: tenant, Collection: "k", ObjectIDs: []uuid.UUID{id},
	})); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(pd.calls) != 0 {
		t.Error("hard-deleted without being asked to")
	}
	if tr.softArgs[id] != 2 {
		t.Errorf("soft delete got rv %d, want 2", tr.softArgs[id])
	}
}

// A batch soft delete leaves a public object alone and reports it: moved to
// the trash, its bytes would stay served (ADR-0027).
func TestBatchSoftDeleteRefusesPublicObjects(t *testing.T) {
	tenant := uuid.New()
	private, public := uuid.New(), uuid.New()
	repo := &lookupRepo{objs: []objecth.Object{
		{ObjectID: private, Collection: "k", ResourceVersion: 1, State: statemachine.StateAvailable},
		{ObjectID: public, Collection: "k", ResourceVersion: 1, PublicURL: "https://cdn.example/x", State: statemachine.StateAvailable},
	}}
	tr := newFakeTransitions()
	e := &BatchDeleteExecutor{Objects: repo, Transitions: tr}
	body, err := e.Execute(context.Background(), mkOp(t, tenant, batchh.BatchDeleteArgs{
		TenantID: tenant, Collection: "k", ObjectIDs: []uuid.UUID{private, public},
	}))
	if err != nil {
		t.Fatal(err)
	}
	resp := decodeDeleteResp(t, body)
	if resp.Succeeded != 1 || resp.Failed != 1 || resp.Failures[0].ObjectID != public.String() {
		t.Errorf("response %+v, want the public object refused and the private one deleted", resp)
	}
	if _, touched := tr.softArgs[public]; touched {
		t.Error("the public object was moved to the trash")
	}
}

// An upload that never completed is not trashed, and the batch says why
// rather than reporting a version conflict nobody caused.
func TestBatchSoftDeleteRefusesPendingObjects(t *testing.T) {
	tenant := uuid.New()
	ok, pending := uuid.New(), uuid.New()
	repo := &lookupRepo{objs: []objecth.Object{
		{ObjectID: ok, Collection: "k", ResourceVersion: 1, State: statemachine.StateAvailable},
		{ObjectID: pending, Collection: "k", ResourceVersion: 1, State: statemachine.StatePending},
	}}
	tr := newFakeTransitions()
	e := &BatchDeleteExecutor{Objects: repo, Transitions: tr}

	body, err := e.Execute(context.Background(), mkOp(t, tenant, batchh.BatchDeleteArgs{
		TenantID: tenant, Collection: "k", ObjectIDs: []uuid.UUID{ok, pending},
	}))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	resp := decodeDeleteResp(t, body)
	if resp.Succeeded != 1 || resp.Failed != 1 {
		t.Fatalf("counts = %+v", resp)
	}
	if _, called := tr.softArgs[pending]; called {
		t.Error("a PENDING object reached the state machine")
	}
	if f := resp.Failures[0]; f.ObjectID != pending.String() || !strings.Contains(f.Reason, "upload has not completed") {
		t.Errorf("failure = %+v, want the pending object with its reason", f)
	}
}
