package multiparth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"uuid"

	"connectrpc.com/connect/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/bucketgate"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
)

// fakeVersionStore is an in-memory VersionSessions.
type fakeVersionStore struct {
	taken    objecth.Object
	takenErr error
	// lock is the taken object's current version's lock.
	lock objecth.ObjectLock
	// initiateErr fails InitiateVersionSession.
	initiateErr  error
	lastInitiate struct {
		args                InitiateArgs
		objectID, versionID uuid.UUID
		storageUploadID     string
	}
	recorded struct {
		versionID     uuid.UUID
		composite     string
		partSizeBytes int64
	}
	recordErr error
	// checksum is what VersionChecksum answers; checksumErr fails it.
	checksum    string
	checksumErr error
}

func (f *fakeVersionStore) TakenObject(context.Context, uuid.UUID, string, string) (objecth.Object, error) {
	return f.taken, f.takenErr
}

func (f *fakeVersionStore) InitiateVersionSession(_ context.Context, args InitiateArgs, objectID, versionID uuid.UUID, storageUploadID, backendID, bucket string) (Session, error) {
	f.lastInitiate.args, f.lastInitiate.objectID, f.lastInitiate.versionID = args, objectID, versionID
	f.lastInitiate.storageUploadID = storageUploadID
	if f.initiateErr != nil {
		return Session{}, f.initiateErr
	}
	return Session{
		UploadID: "up-v", ObjectID: objectID, VersionID: versionID, TenantID: args.TenantID,
		BackendID: backendID, Bucket: bucket, Collection: args.Collection, Key: args.Key,
		Path: args.Path, StorageUploadID: storageUploadID,
	}, nil
}

func (f *fakeVersionStore) RecordVersionCompositeChecksum(_ context.Context, versionID uuid.UUID, composite string, partSizeBytes int64) error {
	f.recorded.versionID, f.recorded.composite, f.recorded.partSizeBytes = versionID, composite, partSizeBytes
	return f.recordErr
}

func (f *fakeVersionStore) VersionChecksum(context.Context, uuid.UUID) (string, error) {
	return f.checksum, f.checksumErr
}

func (f *fakeVersionStore) CurrentLock(context.Context, uuid.UUID, uuid.UUID) (objecth.ObjectLock, error) {
	return f.lock, nil
}

// fakeVersionSM records what it was asked to promote or discard.
type fakeVersionSM struct {
	promoteErr     error
	unchanged      bool
	promoted       uuid.UUID
	placed         *statemachine.Placement
	discarded      uuid.UUID
	discardReason  statemachine.FailureReason
	promoteHookSet bool
}

func (f *fakeVersionSM) PromoteVersionInTx(_ context.Context, versionID uuid.UUID, placed *statemachine.Placement, _ string, _ int64, _, _ string, _ statemachine.Source, onPromoted func(context.Context, pgx.Tx) error) (statemachine.VersionPromotion, error) {
	f.promoted, f.placed, f.promoteHookSet = versionID, placed, onPromoted != nil
	if f.promoteErr != nil {
		return statemachine.VersionPromotion{}, f.promoteErr
	}
	return statemachine.VersionPromotion{Changed: !f.unchanged}, nil
}

func (f *fakeVersionSM) DiscardVersion(_ context.Context, versionID uuid.UUID, reason statemachine.FailureReason) error {
	f.discarded, f.discardReason = versionID, reason
	return nil
}

// recordingLocks records the versions a default lock was applied to.
type recordingLocks struct{ versions []uuid.UUID }

func (r *recordingLocks) OnVersionPromoted(_ context.Context, _ objecth.Object, versionID uuid.UUID) error {
	r.versions = append(r.versions, versionID)
	return nil
}

// testTakenObject is the AVAILABLE object whose key a version upload takes.
var testTakenObject = uuid.MustParse("0190a3b2-7c4d-7e8f-9a0b-aaaaaaaaaaaa")

// takenKeyRepo refuses every new object's session as the key being taken,
// in a bucket whose versioning is as given.
func takenKeyRepo(versioning bool) *fakeRepo {
	return &fakeRepo{
		versioning: versioning,
		lookupBucketFn: func(context.Context, uuid.UUID, string, bucketgate.Access) (string, string, error) {
			return testSessionBackend, testSessionBucket, nil
		},
		initiateSessionFn: func(context.Context, InitiateArgs, uuid.UUID, string, string, string) (Session, error) {
			return Session{}, fmt.Errorf("create multipart object row: %w", &pgconn.PgError{Code: "23505"})
		},
	}
}

// availableAt is an AVAILABLE object whose bytes are in (backend, bucket).
func availableAt(backend, bucket string) objecth.Object {
	return objecth.Object{
		ObjectID: testTakenObject, State: statemachine.StateAvailable,
		Stored: &objecth.BucketRef{BackendID: backend, Bucket: bucket},
	}
}

// A multipart upload to a taken key in a versioned bucket opens a session of
// a new version, at the version's own key, and gives up the storage upload
// it opened at the object's; in a bucket without versioning, the key stays
// taken.
func TestInitiateToATakenKeyOpensAVersionSession(t *testing.T) {
	tid := uuid.New()
	base := InitiateArgs{Collection: "photos", Key: "cat.jpg", ContentType: "image/jpeg", SizeHint: testObjectSize}

	t.Run("versioned bucket", func(t *testing.T) {
		store := &fakeVersionStore{taken: availableAt(testSessionBackend, testSessionBucket)}
		storage := &fakeStorage{}
		h := newHandler(takenKeyRepo(true), storage, allow())
		h.SetVersionSessions(store, &fakeVersionSM{}, nil)
		sess, err := h.InitiateMultipartUpload(authedCtx(tid), base)
		if err != nil {
			t.Fatalf("initiate: %v", err)
		}
		if sess.ObjectID != testTakenObject || sess.VersionID == uuid.Nil() {
			t.Fatalf("session of object %s version %s, want a version of %s", sess.ObjectID, sess.VersionID, testTakenObject)
		}
		wantKey := tid.String() + "/_" + sess.VersionID.String() + "/cat.jpg"
		if got := store.lastInitiate.args.Path.String(); got != wantKey {
			t.Fatalf("version registered at %q, want its own key %q", got, wantKey)
		}
		if n := len(storage.paths); n != 3 || !strings.HasPrefix(storage.paths[1], "abort ") || storage.paths[2] != "initiate "+wantKey {
			t.Fatalf("storage calls %v, want the object's upload aborted, then one at the version's key", storage.paths)
		}
	})

	for name, tc := range map[string]struct {
		versioning bool
		wire       bool
		taken      objecth.Object
		takenErr   error
		initErr    error
		want       connect.Code
	}{
		"bucket without versioning":     {false, true, availableAt(testSessionBackend, testSessionBucket), nil, nil, connect.CodeAlreadyExists},
		"version path not wired":        {true, false, availableAt(testSessionBackend, testSessionBucket), nil, nil, connect.CodeAlreadyExists},
		"object is gone":                {true, true, objecth.Object{}, objecth.ErrObjectNotFound, nil, connect.CodeAlreadyExists},
		"object not available":          {true, true, objecth.Object{ObjectID: testTakenObject, State: statemachine.StatePending}, nil, nil, connect.CodeAlreadyExists},
		"object's bytes in another one": {true, true, availableAt(testSessionBackend, "elsewhere"), nil, nil, connect.CodeFailedPrecondition},
		"object changed meanwhile":      {true, true, availableAt(testSessionBackend, testSessionBucket), nil, objecth.ErrVersionNotRegistered, connect.CodeAborted},
		"store fails":                   {true, true, availableAt(testSessionBackend, testSessionBucket), nil, errors.New("db down"), connect.CodeInternal},
	} {
		t.Run(name, func(t *testing.T) {
			store := &fakeVersionStore{taken: tc.taken, takenErr: tc.takenErr, initiateErr: tc.initErr}
			storage := &fakeStorage{}
			h := newHandler(takenKeyRepo(tc.versioning), storage, allow())
			if tc.wire {
				h.SetVersionSessions(store, &fakeVersionSM{}, nil)
			}
			_, err := h.InitiateMultipartUpload(authedCtx(tid), base)
			wantCode(t, err, tc.want)
			// Every storage upload this call opened is aborted again.
			var opened, aborted int
			for _, c := range storage.paths {
				switch {
				case strings.HasPrefix(c, "initiate "):
					opened++
				case strings.HasPrefix(c, "abort "):
					aborted++
				}
			}
			if opened != aborted {
				t.Fatalf("storage calls %v: %d uploads opened, %d aborted", storage.paths, opened, aborted)
			}
		})
	}
}

// testSessionVersion is the version versionSession uploads.
var testSessionVersion = uuid.MustParse("0190a3b2-7c4d-7e8f-9a0b-bbbbbbbbbbbb")

// versionSession is the test session as the upload of a new version.
func versionSession(tid uuid.UUID) Session {
	s := sessionForTenant(tid)
	s.VersionID = testSessionVersion
	s.Path = testRowPath(tid, testSessionVersion)
	return s
}

func versionSessionRepo(tid uuid.UUID) *fakeRepo {
	repo := sessionRepo(tid)
	repo.getSessionFn = func(context.Context, string) (Session, error) { return versionSession(tid), nil }
	return repo
}

// Completing a version's session records the composite on the version,
// promotes the version settled in the session's bucket, applies its lock and
// credits its bytes; the object's own records are left alone.
func TestCompleteAVersionSessionPromotesTheVersion(t *testing.T) {
	tid := uuid.New()
	repo := versionSessionRepo(tid)
	store, sm, locks := &fakeVersionStore{}, &fakeVersionSM{}, &recordingLocks{}
	versions, quota := &recordingVersions{}, &recordingQuota{}
	objects := &fakeSM{}
	h := NewHandler(repo, &fakeStorage{}, allow(), objects, testTTLPolicy(), testUploadLimits)
	h.SetVersionSessions(store, sm, locks)
	h.SetVersionRecorder(versions)
	h.SetQuotaUpdater(quota)
	if _, err := h.CompleteMultipartUpload(authedCtx(tid), CompleteArgs{UploadID: "up-1", Parts: completeParts()}); err != nil {
		t.Fatalf("complete: %v", err)
	}
	if store.recorded.versionID != testSessionVersion || store.recorded.composite == "" || store.recorded.partSizeBytes != testPartSize {
		t.Fatalf("composite recorded %+v, want the version's", store.recorded)
	}
	if repo.recorded.objectID != uuid.Nil() {
		t.Fatalf("composite recorded on object %s too", repo.recorded.objectID)
	}
	if sm.promoted != testSessionVersion || sm.placed == nil || !sm.placed.Settled || sm.placed.Bucket != testSessionBucket {
		t.Fatalf("promoted %s placed %+v, want the version settled in %s", sm.promoted, sm.placed, testSessionBucket)
	}
	if len(locks.versions) != 1 || locks.versions[0] != testSessionVersion {
		t.Fatalf("default lock applied to %v, want the version", locks.versions)
	}
	// A version stores bytes, not another object (ADR-0054).
	if len(quota.versionSizes) != 1 || quota.versionSizes[0] != testCompletedSize || len(quota.sizes) != 0 {
		t.Fatalf("quota charged version bytes %v and objects %v, want %d and none", quota.versionSizes, quota.sizes, testCompletedSize)
	}
	if len(versions.got) != 0 {
		t.Fatalf("an object's promote recorded %d versions; the version is promoted already", len(versions.got))
	}
	if !repo.deleteCalled {
		t.Fatal("session not dropped after complete")
	}
}

// A completion retried after its version was promoted goes on to a promote
// that changes nothing, and records nothing; one whose version holds other
// parts, or none, is refused.
func TestCompleteAVersionSessionPastPending(t *testing.T) {
	tid := uuid.New()
	composite, err := versionSession(tid).compositeChecksum(completeParts())
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		checksum    string
		checksumErr error
		// goesOn is a completion that goes on; anything else is refused
		// FailedPrecondition.
		goesOn bool
	}{
		"promoted with these parts": {composite, nil, true},
		"promoted with others":      {"other", nil, false},
		"discarded":                 {"", objecth.ErrVersionNotFound, false},
	} {
		t.Run(name, func(t *testing.T) {
			store := &fakeVersionStore{recordErr: ErrNotPending, checksum: tc.checksum, checksumErr: tc.checksumErr}
			sm, locks := &fakeVersionSM{unchanged: true}, &recordingLocks{}
			storage := &fakeStorage{}
			h := newHandler(versionSessionRepo(tid), storage, allow())
			h.SetVersionSessions(store, sm, locks)
			_, err := h.CompleteMultipartUpload(authedCtx(tid), CompleteArgs{UploadID: "up-1", Parts: completeParts()})
			if tc.goesOn {
				if err != nil {
					t.Fatalf("complete: %v", err)
				}
				if len(locks.versions) != 0 {
					t.Fatal("a retried completion applied the lock again")
				}
				return
			}
			wantCode(t, err, connect.CodeFailedPrecondition)
			if len(storage.paths) != 0 {
				t.Fatalf("storage calls %v before a refusal", storage.paths)
			}
		})
	}
}

// Assembled bytes that break the version's registration are deleted from
// the version's key, then the version is discarded.
func TestCompleteAVersionSessionDiscardsMismatchedBytes(t *testing.T) {
	tid := uuid.New()
	sm := &fakeVersionSM{promoteErr: &statemachine.ContentMismatchError{Field: "size", Want: "1", Got: "2"}}
	storage := &fakeStorage{}
	h := newHandler(versionSessionRepo(tid), storage, allow())
	h.SetVersionSessions(&fakeVersionStore{}, sm, nil)
	_, err := h.CompleteMultipartUpload(authedCtx(tid), CompleteArgs{UploadID: "up-1", Parts: completeParts()})
	wantCode(t, err, connect.CodeFailedPrecondition)
	if want := testRowPath(tid, testSessionVersion).String(); len(storage.deleted) != 1 || storage.deleted[0] != want {
		t.Fatalf("deleted %v, want the version's key %s", storage.deleted, want)
	}
	if sm.discarded != testSessionVersion || sm.discardReason != statemachine.FailedContentMismatch {
		t.Fatalf("discarded %s (%s), want the version for its content", sm.discarded, sm.discardReason)
	}
}

// A version promote the object refuses keeps its refusal's code.
func TestCompleteAVersionSessionRefusedByTheObject(t *testing.T) {
	tid := uuid.New()
	for name, cause := range map[string]error{
		"object not available": statemachine.ErrObjectNotAvailable,
		"object moved":         statemachine.ErrVersionPlacement,
	} {
		t.Run(name, func(t *testing.T) {
			h := newHandler(versionSessionRepo(tid), &fakeStorage{}, allow())
			h.SetVersionSessions(&fakeVersionStore{}, &fakeVersionSM{promoteErr: cause}, nil)
			_, err := h.CompleteMultipartUpload(authedCtx(tid), CompleteArgs{UploadID: "up-1", Parts: completeParts()})
			wantCode(t, err, connect.CodeFailedPrecondition)
		})
	}
}

// Aborting a version's session aborts the storage upload at the version's
// key and discards the version, never the object it is a version of.
func TestAbortAVersionSessionDiscardsTheVersion(t *testing.T) {
	tid := uuid.New()
	repo := versionSessionRepo(tid)
	objects, sm, storage := &fakeSM{}, &fakeVersionSM{}, &fakeStorage{}
	h := NewHandler(repo, storage, allow(), objects, testTTLPolicy(), testUploadLimits)
	h.SetVersionSessions(&fakeVersionStore{}, sm, nil)
	if err := h.AbortMultipartUpload(authedCtx(tid), "up-1", SessionRef{}); err != nil {
		t.Fatalf("abort: %v", err)
	}
	if want := "abort " + testRowPath(tid, testSessionVersion).String(); len(storage.paths) != 1 || storage.paths[0] != want {
		t.Fatalf("storage calls %v, want %q", storage.paths, want)
	}
	if !repo.deleteCalled {
		t.Fatal("session not dropped before the discard")
	}
	if sm.discarded != testSessionVersion || sm.discardReason != statemachine.FailedMultipartAborted {
		t.Fatalf("discarded %s (%s), want the version as aborted", sm.discarded, sm.discardReason)
	}
	if objects.failedID != uuid.Nil() {
		t.Fatalf("object %s discarded with its version", objects.failedID)
	}
}

// A version's session on a handler the version path is not wired to is the
// server's fault, before anything is assembled or aborted.
func TestAVersionSessionWithoutTheVersionPath(t *testing.T) {
	tid := uuid.New()
	storage := &fakeStorage{}
	h := newHandler(versionSessionRepo(tid), storage, allow())
	_, err := h.CompleteMultipartUpload(authedCtx(tid), CompleteArgs{UploadID: "up-1", Parts: completeParts()})
	wantCode(t, err, connect.CodeInternal)
	wantCode(t, h.AbortMultipartUpload(authedCtx(tid), "up-1", SessionRef{}), connect.CodeInternal)
	if len(storage.paths) != 0 {
		t.Fatalf("storage calls %v", storage.paths)
	}
}

// denyDelete allows every action but DeleteObject; with tag set, only the
// delete of an object carrying that tag.
type denyDelete struct{ tag string }

func (d denyDelete) IsAuthorized(_ context.Context, _ *cedar.Principal, action cedar.Action, r *cedar.Resource, _ cedar.RequestContext) (cedar.Decision, error) {
	if action != cedar.ActionDeleteObject {
		return cedar.DecisionAllow, nil
	}
	if _, tagged := r.Tags[d.tag]; d.tag == "" || tagged {
		return cedar.DecisionDeny, nil
	}
	return cedar.DecisionAllow, nil
}

// testProtectedTag is the tag a policy forbids deleting an object by.
const testProtectedTag = "protected"

// A multipart upload with replace_existing to a taken key in a bucket with
// versioning off opens a version session marked to replace, once the
// caller may delete the object and no lock holds its current version; in a
// versioned bucket the mark is cleared, since the upload adds a version.
func TestInitiateReplaceExisting(t *testing.T) {
	tid := uuid.New()
	base := InitiateArgs{Collection: "photos", Key: "cat.jpg", ContentType: "image/jpeg", SizeHint: testObjectSize, ReplaceExisting: true}
	for name, tc := range map[string]struct {
		versioning   bool
		authz        cedar.Authorizer
		lock         objecth.ObjectLock
		tags         map[string]string
		want         connect.Code
		wantReplaces bool
	}{
		"a tag the delete is forbidden on":     {authz: denyDelete{tag: testProtectedTag}, tags: map[string]string{testProtectedTag: "yes"}, want: connect.CodePermissionDenied},
		"a tag the delete is not forbidden on": {authz: denyDelete{tag: testProtectedTag}, tags: map[string]string{"other": "yes"}, wantReplaces: true},
		"versioning off":                       {authz: allow(), wantReplaces: true},
		"versioning on":                        {versioning: true, authz: allow()},
		"may not delete":                       {authz: denyDelete{}, want: connect.CodePermissionDenied},
		"current version held":                 {authz: allow(), lock: objecth.ObjectLock{LegalHold: true}, want: connect.CodeFailedPrecondition},
	} {
		t.Run(name, func(t *testing.T) {
			taken := availableAt(testSessionBackend, testSessionBucket)
			taken.Tags = tc.tags
			store := &fakeVersionStore{taken: taken, lock: tc.lock}
			h := newHandler(takenKeyRepo(tc.versioning), &fakeStorage{}, tc.authz)
			h.SetVersionSessions(store, &fakeVersionSM{}, nil)
			_, err := h.InitiateMultipartUpload(authedCtx(tid), base)
			if tc.want != 0 {
				wantCode(t, err, tc.want)
				return
			}
			if err != nil {
				t.Fatalf("initiate: %v", err)
			}
			if store.lastInitiate.args.ReplaceExisting != tc.wantReplaces {
				t.Fatalf("version session replaces %v, want %v", store.lastInitiate.args.ReplaceExisting, tc.wantReplaces)
			}
		})
	}
}
