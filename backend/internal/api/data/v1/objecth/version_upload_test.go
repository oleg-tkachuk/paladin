package objecth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
	"uuid"

	"connectrpc.com/connect/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/checksum"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
)

// An upload to a key that exists in a bucket with versioning on is a new
// version of the object there (ADR-0054, stage 2a); anything else keeps the
// ALREADY_EXISTS refusal.

const (
	versionTestBackend = "backend-7"
	versionTestBucket  = "bucket-7"
	versionTestKey     = "a.txt"
)

// keyTaken is the driver's answer to a second row under a live key.
var keyTaken = &pgconn.PgError{Severity: "ERROR", Code: "23505", Message: `duplicate key value violates unique constraint "objects_live_path_key"`}

// versionRepo is completeRepo whose CreateObject finds the key taken and
// whose FindByPath answers the object there.
type versionRepo struct {
	completeRepo
	pathErr error
	// lock is the object's current version's lock.
	lock ObjectLock
}

func (r *versionRepo) ObjectLock(context.Context, uuid.UUID, uuid.UUID) (ObjectLock, error) {
	return r.lock, nil
}

// denyingAuthorizer refuses one action and allows every other.
type denyingAuthorizer struct{ deny cedar.Action }

func (a denyingAuthorizer) IsAuthorized(_ context.Context, _ *cedar.Principal, action cedar.Action, _ *cedar.Resource, _ cedar.RequestContext) (cedar.Decision, error) {
	if action == a.deny {
		return cedar.DecisionDeny, nil
	}
	return cedar.DecisionAllow, nil
}

func (r *versionRepo) FindByPath(context.Context, uuid.UUID, string, string) (Object, error) {
	if r.pathErr != nil {
		return Object{}, r.pathErr
	}
	return Object{ObjectID: r.obj.ObjectID, Key: r.obj.Key}, nil
}

// fakePendingVersions is a PendingVersionStore in memory.
type fakePendingVersions struct {
	inserted  []PendingVersionArgs
	insertErr error
	pending   map[uuid.UUID]PendingVersion
	getErr    error
}

func (f *fakePendingVersions) InsertPending(_ context.Context, a PendingVersionArgs) error {
	if f.insertErr != nil {
		return f.insertErr
	}
	f.inserted = append(f.inserted, a)
	return nil
}

func (f *fakePendingVersions) GetPending(_ context.Context, id uuid.UUID) (PendingVersion, error) {
	if f.getErr != nil {
		return PendingVersion{}, f.getErr
	}
	pv, ok := f.pending[id]
	if !ok {
		return PendingVersion{}, ErrVersionNotFound
	}
	return pv, nil
}

// fakeVersionPromoter records promotes and discards, running onPromoted on a
// real transition as the transitioner does.
type fakeVersionPromoter struct {
	changed    bool
	replaced   *statemachine.ReplacedVersion
	promoteErr error
	promoted   []uuid.UUID
	placed     *statemachine.Placement
	discarded  []uuid.UUID
	reasons    []statemachine.FailureReason
}

func (f *fakeVersionPromoter) PromoteVersionInTx(ctx context.Context, versionID uuid.UUID, placed *statemachine.Placement, _ string, _ int64, _, _ string, _ statemachine.Source, onPromoted func(context.Context, pgx.Tx) error) (statemachine.VersionPromotion, error) {
	f.promoted = append(f.promoted, versionID)
	f.placed = placed
	if f.promoteErr != nil {
		return statemachine.VersionPromotion{}, f.promoteErr
	}
	if f.changed && onPromoted != nil {
		if err := onPromoted(ctx, nil); err != nil {
			return statemachine.VersionPromotion{}, err
		}
	}
	return statemachine.VersionPromotion{Changed: f.changed, Replaced: f.replaced}, nil
}

func (f *fakeVersionPromoter) DiscardVersion(_ context.Context, versionID uuid.UUID, reason statemachine.FailureReason) error {
	f.discarded = append(f.discarded, versionID)
	f.reasons = append(f.reasons, reason)
	return nil
}

type uploadVersionFixture struct {
	h        *Handler
	repo     *versionRepo
	store    *fakePendingVersions
	promoter *fakeVersionPromoter
	versions *fakeVersionRepo
	events   *fakeEvents
	quota    *fakeQuota
	ctx      context.Context
	tenantID uuid.UUID
}

func newUploadVersionFixture(t *testing.T, st Storage, versioning bool) *uploadVersionFixture {
	t.Helper()
	tenantID := uuid.New()
	ctx := auth.WithPrincipal(context.Background(), &auth.Principal{Subject: "u1", TenantID: tenantID})
	repo := &versionRepo{completeRepo: completeRepo{
		obj:       Object{ObjectID: uuid.NewV7(), TenantID: tenantID, Collection: "docs", Key: versionTestKey, State: statemachine.StateAvailable, ContentType: "text/plain"},
		createErr: keyTaken,
	}}
	repo.meta = BucketMeta{BackendID: versionTestBackend, BucketName: versionTestBucket, VersioningEnabled: versioning}
	f := &uploadVersionFixture{
		repo: repo, store: &fakePendingVersions{pending: map[uuid.UUID]PendingVersion{}},
		promoter: &fakeVersionPromoter{}, versions: newFakeVersionRepo(), events: &fakeEvents{},
		quota: &fakeQuota{}, ctx: ctx, tenantID: tenantID,
	}
	f.h = &Handler{repo: repo, storage: st, policy: &recordingAuthorizer{}, presign: testPresignConfig()}
	f.h.SetVersionHandler(NewVersionHandler(repo, f.versions))
	f.h.SetQuotaUpdater(f.quota)
	f.h.SetEventProducer(f.events)
	f.h.SetVersionUploads(f.store, f.promoter)
	return f
}

func versionUpload() UploadObjectInput {
	return UploadObjectInput{Collection: "docs", Key: versionTestKey, ContentType: "text/plain", SizeBytes: 3, ChecksumAlgo: checksum.SHA256, ChecksumValue: testChecksumValue}
}

// ─── UploadObject ──────────────────────────────────────────────────────────

func TestUploadObjectToATakenKeyRegistersANewVersion(t *testing.T) {
	st := &recordingUploadStorage{}
	f := newUploadVersionFixture(t, st, true)

	out, err := f.h.UploadObject(f.ctx, versionUpload())
	if err != nil {
		t.Fatalf("UploadObject: %v", err)
	}
	if out.VersionID == uuid.Nil() || out.Object.ObjectID != f.repo.obj.ObjectID {
		t.Fatalf("answered version %v of object %v, want a new version of %v", out.VersionID, out.Object.ObjectID, f.repo.obj.ObjectID)
	}
	if len(f.store.inserted) != 1 {
		t.Fatalf("registered %d versions, want 1", len(f.store.inserted))
	}
	got := f.store.inserted[0]
	if got.VersionID != out.VersionID || got.ObjectID != f.repo.obj.ObjectID {
		t.Fatalf("registered %+v, want version %v of the object", got, out.VersionID)
	}
	if got.UploadBackendID != versionTestBackend || got.UploadBucket != versionTestBucket {
		t.Errorf("registered in %s/%s, want the object's bucket", got.UploadBackendID, got.UploadBucket)
	}
	// The URL is signed for the version's own key, never the object's.
	want, err := NewObjectPath(f.tenantID, out.VersionID, versionTestKey)
	if err != nil {
		t.Fatal(err)
	}
	if got.Path != want || st.put == nil || st.put.Path != want {
		t.Fatalf("registered %v, signed %+v; want both at %v", got.Path, st.put, want)
	}
	if got.SizeBytes != 3 || got.ChecksumValue != testChecksumValue {
		t.Errorf("registered size %d checksum %q, want the request's", got.SizeBytes, got.ChecksumValue)
	}
}

func TestUploadObjectToATakenKeyRefusals(t *testing.T) {
	cases := []struct {
		name       string
		versioning bool
		wire       bool
		setup      func(*uploadVersionFixture)
		want       connect.Code
	}{
		{"versioning off", false, true, nil, connect.CodeAlreadyExists},
		{"new-version path not wired", true, false, nil, connect.CodeAlreadyExists},
		{"the object is not available", true, true, func(f *uploadVersionFixture) { f.repo.obj.State = statemachine.StatePending }, connect.CodeAlreadyExists},
		{"the object went between the conflict and the read", true, true, func(f *uploadVersionFixture) { f.repo.pathErr = ErrObjectNotFound }, connect.CodeAlreadyExists},
		{"the collection is bound elsewhere", true, true, func(f *uploadVersionFixture) { f.repo.meta.BucketName = "bucket-8" }, connect.CodeFailedPrecondition},
		{"the object changed before the version was registered", true, true, func(f *uploadVersionFixture) { f.store.insertErr = ErrVersionNotRegistered }, connect.CodeAborted},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := &recordingUploadStorage{}
			f := newUploadVersionFixture(t, st, tc.versioning)
			if !tc.wire {
				f.h.SetVersionUploads(nil, nil)
			}
			if tc.setup != nil {
				tc.setup(f)
			}
			_, err := f.h.UploadObject(f.ctx, versionUpload())
			if got := connect.CodeOf(err); got != tc.want {
				t.Fatalf("code = %v (err %v), want %v", got, err, tc.want)
			}
			if len(f.store.inserted) != 0 || st.put != nil {
				t.Fatal("a refused upload registered a version or signed a URL")
			}
		})
	}
}

// An upload with replace_existing to a taken key is a version marked to
// replace in a bucket with versioning off; in one with versioning on it is
// a plain new version. Without the flag, versioning off keeps the refusal.
func TestUploadObjectReplaceExisting(t *testing.T) {
	retained := time.Now().Add(time.Hour)
	cases := []struct {
		name         string
		versioning   bool
		replace      bool
		setup        func(*uploadVersionFixture)
		wantCode     connect.Code
		wantReplaces bool
	}{
		{name: "versioning off, replacing", replace: true, wantReplaces: true},
		{name: "versioning on, replacing", versioning: true, replace: true},
		{name: "versioning off, not replacing", wantCode: connect.CodeAlreadyExists},
		{name: "the object is in the trash", replace: true, wantCode: connect.CodeAlreadyExists,
			setup: func(f *uploadVersionFixture) { f.repo.obj.State = statemachine.StateDeleted }},
		{name: "an upload of the object in flight", replace: true, wantCode: connect.CodeAlreadyExists,
			setup: func(f *uploadVersionFixture) { f.repo.obj.State = statemachine.StatePending }},
		{name: "the caller may not delete the object", replace: true, wantCode: connect.CodePermissionDenied,
			setup: func(f *uploadVersionFixture) { f.h.policy = denyingAuthorizer{deny: cedar.ActionDeleteObject} }},
		{name: "under legal hold", replace: true, wantCode: connect.CodeFailedPrecondition,
			setup: func(f *uploadVersionFixture) { f.repo.lock = ObjectLock{LegalHold: true} }},
		{name: "under governance retention", replace: true, wantCode: connect.CodeFailedPrecondition,
			setup: func(f *uploadVersionFixture) {
				f.repo.lock = ObjectLock{Mode: LockModeGovernance, RetainUntil: &retained}
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := &recordingUploadStorage{}
			f := newUploadVersionFixture(t, st, tc.versioning)
			if tc.setup != nil {
				tc.setup(f)
			}
			in := versionUpload()
			in.ReplaceExisting = tc.replace
			_, err := f.h.UploadObject(f.ctx, in)
			if tc.wantCode != 0 {
				if got := connect.CodeOf(err); got != tc.wantCode {
					t.Fatalf("code = %v (err %v), want %v", got, err, tc.wantCode)
				}
				if len(f.store.inserted) != 0 || st.put != nil {
					t.Fatal("a refused upload registered a version or signed a URL")
				}
				return
			}
			if err != nil {
				t.Fatalf("UploadObject: %v", err)
			}
			if len(f.store.inserted) != 1 || f.store.inserted[0].ReplacesCurrent != tc.wantReplaces {
				t.Fatalf("registered %+v, want one version replacing %v", f.store.inserted, tc.wantReplaces)
			}
		})
	}
}

// A completion whose promote replaced a version gives its bytes back to the
// quota, after charging the new ones.
func TestCompleteObjectCreditsTheReplacedVersion(t *testing.T) {
	f := newUploadVersionFixture(t, headStorage{etag: "e2", size: 3}, false)
	f.promoter.changed = true
	f.promoter.replaced = &statemachine.ReplacedVersion{ObjectID: f.repo.obj.ObjectID, VersionID: uuid.NewV7(), SizeBytes: 9}
	id := f.pendingVersionOf(f.repo.obj.ObjectID)
	if _, err := f.complete(id.String()); err != nil {
		t.Fatalf("CompleteObject: %v", err)
	}
	if len(f.quota.stored) != 1 || len(f.quota.credited) != 1 || f.quota.credited[0] != 9 {
		t.Errorf("quota stored %v, credited %v; want the new bytes charged and the replaced 9 credited", f.quota.stored, f.quota.credited)
	}
}

// A lock placed on the current version after the upload was signed refuses
// its completion as FailedPrecondition, as the promote's delete refused it.
func TestCompleteObjectRefusesAReplaceUnderALockPlacedSince(t *testing.T) {
	f := newUploadVersionFixture(t, headStorage{etag: "e2", size: 3}, false)
	f.promoter.promoteErr = fmt.Errorf("%w: under legal hold", statemachine.ErrVersionLocked)
	id := f.pendingVersionOf(f.repo.obj.ObjectID)
	_, err := f.complete(id.String())
	if got := connect.CodeOf(err); got != connect.CodeFailedPrecondition {
		t.Fatalf("code = %v (err %v), want FailedPrecondition", got, err)
	}
}

// ─── CompleteObject ────────────────────────────────────────────────────────

// pendingVersionOf registers a PENDING version of the fixture's object.
func (f *uploadVersionFixture) pendingVersionOf(objectID uuid.UUID) uuid.UUID {
	id := uuid.NewV7()
	path, _ := NewObjectPath(f.tenantID, id, versionTestKey)
	f.store.pending[id] = PendingVersion{
		VersionID: id, ObjectID: objectID, TenantID: f.tenantID, StorageKey: path.String(),
		ChecksumAlgo: checksum.SHA256, Checksum: testChecksumValue,
		Upload: storedIn(versionTestBackend, versionTestBucket),
	}
	return id
}

func (f *uploadVersionFixture) complete(versionID string) (*Object, error) {
	return f.h.CompleteObject(f.ctx, CompleteObjectInput{Collection: "docs", ObjectID: f.repo.obj.ObjectID.String(), VersionID: versionID})
}

func TestCompleteObjectPromotesTheVersion(t *testing.T) {
	f := newUploadVersionFixture(t, headStorage{etag: "e2", size: 3}, true)
	f.promoter.changed = true
	id := f.pendingVersionOf(f.repo.obj.ObjectID)

	got, err := f.complete(id.String())
	if err != nil {
		t.Fatalf("CompleteObject: %v", err)
	}
	if got.ObjectID != f.repo.obj.ObjectID {
		t.Errorf("answered %v, want the object", got.ObjectID)
	}
	if len(f.promoter.promoted) != 1 || f.promoter.promoted[0] != id {
		t.Fatalf("promoted %v, want the version %v", f.promoter.promoted, id)
	}
	if f.promoter.placed == nil || f.promoter.placed.Bucket != versionTestBucket {
		t.Errorf("promoted placed at %+v, want the version's bucket", f.promoter.placed)
	}
	if len(f.events.evts) != 1 || f.events.evts[0].Type != "paladin.object.uploaded" {
		t.Fatalf("events = %+v, want one paladin.object.uploaded", f.events.evts)
	}
	// A version stores bytes, not another object (ADR-0054).
	if f.quota.calls != 0 || len(f.quota.stored) != 1 {
		t.Errorf("quota charged %d objects and %v version bytes, want none and one", f.quota.calls, f.quota.stored)
	}
}

// A retry after the promote finds no PENDING row and answers the object.
func TestCompleteObjectOfAPromotedVersionIsANoOp(t *testing.T) {
	f := newUploadVersionFixture(t, headStorage{}, true)
	id := uuid.NewV7()
	f.versions.fixedGet = map[uuid.UUID]ObjectVersion{id: {VersionID: id, ObjectID: f.repo.obj.ObjectID}}

	if _, err := f.complete(id.String()); err != nil {
		t.Fatalf("CompleteObject of a promoted version: %v", err)
	}
	if len(f.promoter.promoted) != 0 {
		t.Fatal("a promoted version was promoted again")
	}
}

func TestCompleteObjectVersionRefusals(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*uploadVersionFixture) string
		want  connect.Code
	}{
		{"not a uuid", func(*uploadVersionFixture) string { return "not-a-uuid" }, connect.CodeInvalidArgument},
		{"no such version", func(*uploadVersionFixture) string { return uuid.NewV7().String() }, connect.CodeNotFound},
		{"a version of another object", func(f *uploadVersionFixture) string { return f.pendingVersionOf(uuid.NewV7()).String() }, connect.CodeNotFound},
		{"the object left AVAILABLE", func(f *uploadVersionFixture) string {
			f.promoter.promoteErr = statemachine.ErrObjectNotAvailable
			return f.pendingVersionOf(f.repo.obj.ObjectID).String()
		}, connect.CodeFailedPrecondition},
		{"the object's bytes moved", func(f *uploadVersionFixture) string {
			f.promoter.promoteErr = statemachine.ErrVersionPlacement
			return f.pendingVersionOf(f.repo.obj.ObjectID).String()
		}, connect.CodeFailedPrecondition},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newUploadVersionFixture(t, headStorage{etag: "e", size: 3}, true)
			_, err := f.complete(tc.setup(f))
			if got := connect.CodeOf(err); got != tc.want {
				t.Fatalf("code = %v (err %v), want %v", got, err, tc.want)
			}
			if len(f.events.evts) != 0 {
				t.Fatal("a refused completion announced an upload")
			}
		})
	}
}

// Bytes that broke the version's registration are deleted, then the version.
func TestCompleteObjectDiscardsAMismatchedVersion(t *testing.T) {
	st := &deletingStorage{headStorage: headStorage{etag: "e", size: 4}}
	f := newUploadVersionFixture(t, st, true)
	f.promoter.promoteErr = &statemachine.ContentMismatchError{Field: "size", Want: "3", Got: "4"}
	id := f.pendingVersionOf(f.repo.obj.ObjectID)

	_, err := f.complete(id.String())
	if connect.CodeOf(err) != connect.CodeFailedPrecondition || !errors.Is(err, statemachine.ErrContentMismatch) {
		t.Fatalf("err = %v, want FailedPrecondition naming the mismatch", err)
	}
	if len(st.deleted) != 1 || !strings.Contains(st.deleted[0], id.String()) {
		t.Fatalf("deleted %v, want the version's own bytes", st.deleted)
	}
	if len(f.promoter.discarded) != 1 || f.promoter.reasons[0] != statemachine.FailedContentMismatch {
		t.Fatalf("discarded %v for %v, want the version for a content mismatch", f.promoter.discarded, f.promoter.reasons)
	}
}
