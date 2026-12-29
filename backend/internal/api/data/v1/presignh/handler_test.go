package presignh

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/apiutil"

	"connectrpc.com/connect/v2"

	"github.com/oleg-tkachuk/limes"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/bucketgate"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth/captest"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
	"github.com/oleg-tkachuk/paladin/backend/internal/presignttl"
	"github.com/oleg-tkachuk/paladin/backend/internal/uploadpolicy"
)

// Lifetimes the tests sign under: distinct per operation, so a handler that
// resolved the wrong operation's default cannot pass by coincidence.
const (
	testGetTTL  = 10 * time.Minute
	testPutTTL  = 20 * time.Minute
	testPartTTL = 30 * time.Minute
	testMaxTTL  = 2 * time.Hour
)

func testConfig(t *testing.T) Config {
	t.Helper()
	p, err := presignttl.New(testGetTTL, testPutTTL, testPartTTL, testMaxTTL)
	if err != nil {
		t.Fatal(err)
	}
	return Config{TTL: p}
}

// --- fakes ---------------------------------------------------------------

// fakeRepo is a configurable in-memory Repository. Each method delegates to
// a func field so a test can drive a specific branch; nil funcs return a
// healthy default so tests only wire the methods they exercise.
type fakeRepo struct {
	lookupObjectFn func(ctx context.Context, tenantID uuid.UUID, collection string, objectID uuid.UUID) (ObjectRef, error)
	lookupMetaFn   func(ctx context.Context, tenantID uuid.UUID, collection string, access bucketgate.Access) (objecth.BucketMeta, error)
	extendErr      error
	// writesCloseAt is the bucket's write deadline; zero for none.
	writesCloseAt time.Time

	// captured args.
	lastBucketAccess bucketgate.Access
	extendCalled     bool
	extendTenant     uuid.UUID
	extendObject     uuid.UUID
	extendTo         time.Time
}

func (f *fakeRepo) LookupObject(ctx context.Context, tenantID uuid.UUID, collection string, objectID uuid.UUID) (ObjectRef, error) {
	if f.lookupObjectFn == nil {
		return recorded(ObjectRef{Collection: collection, Key: "phys-key", State: "AVAILABLE", ContentType: "image/png"}, tenantID, objectID), nil
	}
	ref, err := f.lookupObjectFn(ctx, tenantID, collection, objectID)
	if ref.Upload == nil {
		// Every row is anchored to the bucket its first URL was signed for.
		ref.Upload = &objecth.BucketRef{BackendID: "backend-1", Bucket: "bucket-1", State: bucketgate.State{Enabled: true, ProvisionState: bucketgate.ProvisionReady}}
	}
	return recorded(ref, tenantID, objectID), err
}

// recorded is ref as the store reads it: every row records the path of its
// bytes (objects.storage_key is NOT NULL). A fixture that set none gets its
// row's own layout, "<tenant>/_<object id>/<key>", which no composition of
// its collection and key gives (ADR-0052).
func recorded(ref ObjectRef, tenantID, objectID uuid.UUID) ObjectRef {
	if ref.StorageKey == "" {
		ref.StorageKey = tenantID.String() + "/_" + objectID.String() + "/" + ref.Key
	}
	return ref
}

func (f *fakeRepo) LookupBucketMeta(ctx context.Context, tenantID uuid.UUID, collection string, access bucketgate.Access) (objecth.BucketMeta, error) {
	f.lastBucketAccess = access
	if f.lookupMetaFn == nil {
		return objecth.BucketMeta{BackendID: "backend-1", BucketName: "bucket-1"}, nil
	}
	return f.lookupMetaFn(ctx, tenantID, collection, access)
}

// UploadWritesCloseAt answers the deadline the test set, none by default.
func (f *fakeRepo) UploadWritesCloseAt(context.Context, uuid.UUID, string, string) (time.Time, bool, error) {
	return f.writesCloseAt, !f.writesCloseAt.IsZero(), nil
}

func (f *fakeRepo) ExtendPendingPresign(_ context.Context, tenantID, objectID uuid.UUID, expiresAt time.Time) error {
	f.extendCalled = true
	f.extendTenant, f.extendObject, f.extendTo = tenantID, objectID, expiresAt
	return f.extendErr
}

// registeredSize and registeredChecksum are what the pending object was
// registered with.
const (
	registeredSize     int64 = 4096
	registeredChecksum       = "47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU="
)

// pendingRepo serves a PENDING object with its registration.
func pendingRepo() *fakeRepo {
	return &fakeRepo{lookupObjectFn: func(_ context.Context, _ uuid.UUID, ok string, _ uuid.UUID) (ObjectRef, error) {
		size := registeredSize
		return ObjectRef{
			Collection: ok, Key: "phys", State: "PENDING", ContentType: "image/png",
			SizeBytes: &size, ChecksumAlgo: "SHA256", ChecksumValue: registeredChecksum,
		}, nil
	}}
}

// fakeStorage records the args the handler forwards so tests can assert the
// TTL-resolution and arg-plumbing contract without a real S3 presigner.
type fakeStorage struct {
	err error

	putCalled bool

	gotTTL         time.Duration
	gotContentType string
	gotBackendID   string
	gotBucket      string
	gotPut         objecth.PresignPutArgs
}

// putExpiry is what the fake presigner reports as the PUT URL's expiry; the
// reaper deadline must be moved to exactly this instant.
var putExpiry = time.Unix(200, 0)

func (f *fakeStorage) PresignPut(_ context.Context, a objecth.PresignPutArgs) (string, map[string]string, time.Time, error) {
	f.putCalled = true
	f.gotTTL, f.gotContentType = a.TTL, a.ContentType
	f.gotBackendID, f.gotBucket = a.BackendID, a.Bucket
	f.gotPut = a
	if f.err != nil {
		return "", nil, time.Time{}, f.err
	}
	return "https://s3/put", map[string]string{"h": "put"}, putExpiry, nil
}

// fakePolicy is a cedar.Authorizer whose decision/error are fixed per test.
// It records the action it was asked about so tests can assert the handler
// routes the correct cedar action per RPC.
type fakePolicy struct {
	decision    cedar.Decision
	err         error
	gotAction   cedar.Action
	gotResource *cedar.Resource
}

func (f *fakePolicy) IsAuthorized(_ context.Context, _ *cedar.Principal, action cedar.Action, r *cedar.Resource, _ cedar.RequestContext) (cedar.Decision, error) {
	f.gotAction = action
	if r != nil {
		cp := *r
		f.gotResource = &cp
	}
	return f.decision, f.err
}

// allowPolicy is the common "authz permits" authorizer.
func allowPolicy() *fakePolicy { return &fakePolicy{decision: cedar.DecisionAllow} }

// --- context helpers -----------------------------------------------------

func authedCtx(tid uuid.UUID) context.Context {
	return auth.WithPrincipal(context.Background(), &auth.Principal{Subject: "u1", TenantID: tid})
}

// authedCtxWithCap authorises exactly `ops`; a missing op drives the
// PermissionDenied branch of auth.AssertCapabilityOp.
func authedCtxWithCap(t *testing.T, tid uuid.UUID, ops ...limes.Op) context.Context {
	t.Helper()
	return auth.WithCapability(authedCtx(tid), captest.Verified(t, limes.Capability{
		Subject: limes.Principal{TenantID: tid},
		Caveats: limes.Caveats{Ops: ops},
	}))
}

func wantCode(t *testing.T, err error, want connect.Code) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error with code %v, got nil", want)
	}
	if got := connect.CodeOf(err); got != want {
		t.Fatalf("error code: got %v, want %v (err=%v)", got, want, err)
	}
}

const validObjectID = "11111111-1111-1111-1111-111111111111"

// --- RegenerateUploadURL -------------------------------------------------

func TestRegenerateUploadURL(t *testing.T) {
	tid := uuid.New()
	cfg := testConfig(t)

	t.Run("unauthenticated", func(t *testing.T) {
		h := NewHandler(pendingRepo(), &fakeStorage{}, allowPolicy(), cfg)
		_, err := h.RegenerateUploadURL(context.Background(), "obj", validObjectID, 0)
		wantCode(t, err, connect.CodeUnauthenticated)
	})

	t.Run("missing object_id → invalid argument", func(t *testing.T) {
		h := NewHandler(pendingRepo(), &fakeStorage{}, allowPolicy(), cfg)
		_, err := h.RegenerateUploadURL(authedCtx(tid), "obj", "", 0)
		wantCode(t, err, connect.CodeInvalidArgument)
	})

	t.Run("unparseable object_id → invalid argument", func(t *testing.T) {
		h := NewHandler(pendingRepo(), &fakeStorage{}, allowPolicy(), cfg)
		_, err := h.RegenerateUploadURL(authedCtx(tid), "obj", "nope", 0)
		wantCode(t, err, connect.CodeInvalidArgument)
	})

	t.Run("AVAILABLE state rejects PUT → failed precondition", func(t *testing.T) {
		h := NewHandler(&fakeRepo{}, &fakeStorage{}, allowPolicy(), cfg)
		_, err := h.RegenerateUploadURL(authedCtx(tid), "obj", validObjectID, 0)
		wantCode(t, err, connect.CodeFailedPrecondition)
	})

	t.Run("capability lacks put op → permission denied", func(t *testing.T) {
		h := NewHandler(pendingRepo(), &fakeStorage{}, allowPolicy(), cfg)
		ctx := authedCtxWithCap(t, tid, auth.OpPresign) // missing OpPut
		_, err := h.RegenerateUploadURL(ctx, "obj", validObjectID, 0)
		wantCode(t, err, connect.CodePermissionDenied)
	})

	t.Run("policy denies → permission denied", func(t *testing.T) {
		h := NewHandler(pendingRepo(), &fakeStorage{}, &fakePolicy{decision: cedar.DecisionDeny}, cfg)
		_, err := h.RegenerateUploadURL(authedCtx(tid), "obj", validObjectID, 0)
		wantCode(t, err, connect.CodePermissionDenied)
	})

	t.Run("bucket resolve error → not found", func(t *testing.T) {
		repo := pendingRepo()
		repo.lookupMetaFn = func(context.Context, uuid.UUID, string, bucketgate.Access) (objecth.BucketMeta, error) {
			return objecth.BucketMeta{}, fmt.Errorf("route missing: %w", apiutil.ErrNotFound)
		}
		h := NewHandler(repo, &fakeStorage{}, allowPolicy(), cfg)
		_, err := h.RegenerateUploadURL(authedCtx(tid), "obj", validObjectID, 0)
		wantCode(t, err, connect.CodeNotFound)
	})

	t.Run("ttl above max_ttl → invalid argument", func(t *testing.T) {
		st := &fakeStorage{}
		h := NewHandler(pendingRepo(), st, allowPolicy(), cfg)
		_, err := h.RegenerateUploadURL(authedCtx(tid), "obj", validObjectID, testMaxTTL+time.Minute)
		wantCode(t, err, connect.CodeInvalidArgument)
		if st.putCalled {
			t.Fatal("a URL was signed for a refused TTL")
		}
	})

	t.Run("storage presigner error → internal, deadline untouched", func(t *testing.T) {
		repo := pendingRepo()
		h := NewHandler(repo, &fakeStorage{err: errors.New("sigv4 failed")}, allowPolicy(), cfg)
		_, err := h.RegenerateUploadURL(authedCtx(tid), "obj", validObjectID, 0)
		wantCode(t, err, connect.CodeInternal)
		if repo.extendCalled {
			t.Fatal("the reaper deadline moved for a URL that was never issued")
		}
	})

	// The object can leave PENDING between the lookup and the deadline
	// update — completed by an event, failed by the reaper. The URL just
	// signed must not reach the caller then.
	t.Run("object left PENDING before the deadline moved → failed precondition", func(t *testing.T) {
		repo := pendingRepo()
		repo.extendErr = ErrNotPending
		h := NewHandler(repo, &fakeStorage{}, allowPolicy(), cfg)
		_, err := h.RegenerateUploadURL(authedCtx(tid), "obj", validObjectID, 0)
		wantCode(t, err, connect.CodeFailedPrecondition)
	})

	t.Run("deadline store error → internal", func(t *testing.T) {
		repo := pendingRepo()
		repo.extendErr = errors.New("db down")
		h := NewHandler(repo, &fakeStorage{}, allowPolicy(), cfg)
		_, err := h.RegenerateUploadURL(authedCtx(tid), "obj", validObjectID, 0)
		wantCode(t, err, connect.CodeInternal)
	})

	// The regression this RPC was broken by: the connect shim passed an empty
	// Content-Type, which the SDK signs as an empty header, so the
	// regenerated URL refused the Content-Type the original accepted. The
	// URL is signed with the type stored on the row.
	t.Run("signs the stored Content-Type", func(t *testing.T) {
		st := &fakeStorage{}
		h := NewHandler(pendingRepo(), st, allowPolicy(), cfg)
		if _, err := h.RegenerateUploadURL(authedCtx(tid), "obj", validObjectID, 0); err != nil {
			t.Fatal(err)
		}
		if st.gotContentType != "image/png" {
			t.Fatalf("signed Content-Type = %q, want the row's image/png", st.gotContentType)
		}
	})

	// The second regression: presign_expires_at stayed at the FIRST URL's
	// expiry, so the reaper failed the row under a client holding a fresh,
	// valid URL.
	t.Run("moves the reaper deadline to the new URL's expiry", func(t *testing.T) {
		repo := pendingRepo()
		h := NewHandler(repo, &fakeStorage{}, allowPolicy(), cfg)
		if _, err := h.RegenerateUploadURL(authedCtx(tid), "obj", validObjectID, 0); err != nil {
			t.Fatal(err)
		}
		if !repo.extendCalled {
			t.Fatal("presign_expires_at was not moved")
		}
		if repo.extendTenant != tid || repo.extendObject.String() != validObjectID {
			t.Fatalf("deadline moved for tenant=%s object=%s, want %s/%s", repo.extendTenant, repo.extendObject, tid, validObjectID)
		}
		if !repo.extendTo.Equal(putExpiry) {
			t.Fatalf("deadline moved to %v, want the URL's expiry %v", repo.extendTo, putExpiry)
		}
	})

	completion := []struct {
		name   string
		events bool
		want   objecth.CompletionMode
	}{
		{"events backend → implicit", true, objecth.CompletionModeImplicit},
		{"no events → explicit", false, objecth.CompletionModeExplicit},
	}
	for _, tc := range completion {
		t.Run("completion mode: "+tc.name, func(t *testing.T) {
			repo := pendingRepo()
			repo.lookupMetaFn = func(context.Context, uuid.UUID, string, bucketgate.Access) (objecth.BucketMeta, error) {
				return objecth.BucketMeta{BackendID: "backend-1", BucketName: "bucket-1", EventsEnabled: tc.events}, nil
			}
			h := NewHandler(repo, &fakeStorage{}, allowPolicy(), cfg)
			out, err := h.RegenerateUploadURL(authedCtx(tid), "obj", validObjectID, 0)
			if err != nil {
				t.Fatal(err)
			}
			if out.CompletionMode != tc.want {
				t.Fatalf("completion mode = %v, want %v", out.CompletionMode, tc.want)
			}
		})
	}

	t.Run("ok: put_ttl by default, write bucket, presign-put action", func(t *testing.T) {
		repo := pendingRepo()
		st := &fakeStorage{}
		pol := allowPolicy()
		h := NewHandler(repo, st, pol, cfg)
		out, err := h.RegenerateUploadURL(authedCtx(tid), "obj", validObjectID, 0)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if out.URL != "https://s3/put" || out.Headers["h"] != "put" || !out.ExpiresAt.Equal(putExpiry) {
			t.Fatalf("passthrough mismatch: %+v", out)
		}
		if st.gotTTL != testPutTTL {
			t.Fatalf("TTL = %v, want put_ttl %v", st.gotTTL, testPutTTL)
		}
		if repo.lastBucketAccess != bucketgate.BytesWrite {
			t.Fatal("PUT must resolve bucket with write=true")
		}
		if pol.gotAction != cedar.ActionPresignPut {
			t.Fatalf("cedar action: got %q want %q", pol.gotAction, cedar.ActionPresignPut)
		}
		// The bucket must be on the authz Resource — resolved BEFORE the Cedar
		// check — or a bucket:/collection:-scoped PAT is fail-closed on PUT.
		if pol.gotResource == nil || pol.gotResource.BucketName != "bucket-1" || pol.gotResource.BackendID != "backend-1" {
			t.Fatalf("authz Resource missing physical binding: %+v", pol.gotResource)
		}
	})
}

// A bucket's max_presign_get_ttl / max_presign_put_ttl were stored and never
// read; they now narrow max_ttl for URLs into that bucket.
func TestBucketTTLCeilings(t *testing.T) {
	tid := uuid.New()
	cfg := testConfig(t)
	const ceiling = 3 * time.Minute // below every test default
	ceilingRepo := func(base *fakeRepo, c uploadpolicy.BucketConstraints) *fakeRepo {
		base.lookupMetaFn = func(context.Context, uuid.UUID, string, bucketgate.Access) (objecth.BucketMeta, error) {
			return objecth.BucketMeta{BackendID: "backend-1", BucketName: "bucket-1", Constraints: c}, nil
		}
		return base
	}

	t.Run("regenerate: the put ceiling applies, the get ceiling does not", func(t *testing.T) {
		st := &fakeStorage{}
		h := NewHandler(ceilingRepo(pendingRepo(), uploadpolicy.BucketConstraints{MaxPresignPutTTL: ceiling, MaxPresignGetTTL: time.Second}), st, allowPolicy(), cfg)
		if _, err := h.RegenerateUploadURL(authedCtx(tid), "obj", validObjectID, 0); err != nil {
			t.Fatal(err)
		}
		if st.gotTTL != ceiling {
			t.Fatalf("TTL = %v, want the put ceiling %v", st.gotTTL, ceiling)
		}
	})

	t.Run("regenerate: above the put ceiling is refused", func(t *testing.T) {
		st := &fakeStorage{}
		h := NewHandler(ceilingRepo(pendingRepo(), uploadpolicy.BucketConstraints{MaxPresignPutTTL: ceiling}), st, allowPolicy(), cfg)
		_, err := h.RegenerateUploadURL(authedCtx(tid), "obj", validObjectID, ceiling+time.Second)
		wantCode(t, err, connect.CodeInvalidArgument)
		if st.putCalled {
			t.Fatal("signed above the bucket ceiling")
		}
	})
}

// RegenerateUploadUrl signed a URL bound to nothing — no size, no checksum —
// for an object registered with both. It now signs exactly what the object
// was registered with, and refuses a row that has no registration to bind.
func TestRegenerateSignsTheRegistration(t *testing.T) {
	tid := uuid.New()
	cfg := testConfig(t)
	t.Run("size and checksum are signed", func(t *testing.T) {
		st := &fakeStorage{}
		h := NewHandler(pendingRepo(), st, allowPolicy(), cfg)
		if _, err := h.RegenerateUploadURL(authedCtx(tid), "obj", validObjectID, 0); err != nil {
			t.Fatal(err)
		}
		if st.gotPut.SizeBytes != registeredSize || st.gotPut.ChecksumValue != registeredChecksum || st.gotPut.ChecksumAlgo != "SHA256" {
			t.Fatalf("signed %+v, want the registration", st.gotPut)
		}
	})
	t.Run("a row without a registration is refused", func(t *testing.T) {
		repo := &fakeRepo{lookupObjectFn: func(_ context.Context, _ uuid.UUID, ok string, _ uuid.UUID) (ObjectRef, error) {
			return ObjectRef{Collection: ok, Key: "phys", State: "PENDING", ContentType: "image/png"}, nil
		}}
		st := &fakeStorage{}
		_, err := NewHandler(repo, st, allowPolicy(), cfg).RegenerateUploadURL(authedCtx(tid), "obj", validObjectID, 0)
		wantCode(t, err, connect.CodeFailedPrecondition)
		if st.putCalled {
			t.Fatal("an unbound URL was signed")
		}
	})
}
