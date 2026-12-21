//go:build integration

package components

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"testing"
	"time"
	"uuid"

	"connectrpc.com/connect/v2"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/multiparth"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	"github.com/oleg-tkachuk/paladin/backend/internal/checksum"
	"github.com/oleg-tkachuk/paladin/backend/internal/presignttl"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
	"github.com/oleg-tkachuk/paladin/backend/internal/uploadpolicy"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
)

// A multipart upload to a key that exists, in a versioned bucket, uploads a
// new version of the object under a key of its own (ADR-0054, stage 2b), as a
// single upload does: completing it makes the version current, aborting it or
// its expiry discards the version and owes its key and its storage upload.

// multipartVersionLimits are S3's own part limits, so an upload of a few
// bytes is one part.
var multipartVersionLimits = uploadpolicy.Limits{
	MaxObjectSize: uploadpolicy.S3MaxPartSize, MaxMultipartSize: 1 << 30,
	MinPartSize: uploadpolicy.S3MinPartSize, MaxPartSize: uploadpolicy.S3MaxPartSize,
	MaxParts: uploadpolicy.S3MaxParts,
}

// versionRecorderBridge hands an object's first promote to the version
// handler, as the server's multipart adapter does.
type versionRecorderBridge struct{ v *objecth.VersionHandler }

func (b versionRecorderBridge) OnPromote(ctx context.Context, vo multiparth.VersionedObject) error {
	return b.v.OnPromote(ctx, objecth.Object{
		ObjectID: vo.ObjectID, TenantID: vo.TenantID, Collection: vo.Collection, Key: vo.Key,
		SizeBytes: vo.SizeBytes, ETag: vo.ETag, ChecksumAlgo: vo.ChecksumAlgo, Checksum: vo.Checksum,
		ChecksumPartSizeBytes: vo.ChecksumPartSizeBytes,
	})
}

// multipartVersionHandler is the data plane's multipart handler over the
// fixture's database and bucket, with the new-version path wired as the
// server wires it.
func multipartVersionHandler(t *testing.T, v versionedFixture) *multiparth.Handler {
	t.Helper()
	ttl, err := presignttl.New(urlKeyTTL, urlKeyTTL, urlKeyTTL, urlKeyTTL)
	if err != nil {
		t.Fatal(err)
	}
	q := sqlc.New(v.pool)
	repo := adapters.NewMultipartRepo(q, v.pool)
	sm := statemachine.New(v.pool)
	versions := objecth.NewVersionHandler(adapters.NewObjectRepo(q, v.pool), adapters.NewObjectVersionRepo(q))
	h := multiparth.NewHandler(repo, v.store.multipart, allowAll{}, sm, ttl, multipartVersionLimits)
	h.SetVersionRecorder(versionRecorderBridge{versions})
	h.SetVersionSessions(repo, sm, versions)
	h.SetLogger(zap.NewNop())
	return h
}

// initiate opens a one-part multipart upload of body at versionUploadKey.
func initiate(t *testing.T, ctx context.Context, h *multiparth.Handler, f fixture, body []byte) *multiparth.Session {
	t.Helper()
	sess, err := h.InitiateMultipartUpload(ctx, multiparth.InitiateArgs{
		Collection: f.collection, Key: versionUploadKey, ContentType: urlKeyContentType,
		SizeHint: int64(len(body)), ChecksumAlgo: checksum.SHA256,
	})
	if err != nil {
		t.Fatalf("InitiateMultipartUpload: %v", err)
	}
	if sess.TotalParts != 1 {
		t.Fatalf("upload of %d bytes planned in %d parts, want one", len(body), sess.TotalParts)
	}
	return sess
}

// uploadMultipart uploads body at versionUploadKey in one part and completes
// the upload.
func uploadMultipart(t *testing.T, ctx context.Context, h *multiparth.Handler, f fixture, body []byte) *multiparth.Session {
	t.Helper()
	sess := initiate(t, ctx, h, f, body)
	sum := sha256.Sum256(body)
	partSum := base64.StdEncoding.EncodeToString(sum[:])
	url, headers, _, err := h.PresignPart(ctx, sess.UploadID, 1, urlKeyTTL, partSum, multiparth.SessionRef{})
	if err != nil {
		t.Fatalf("PresignPart: %v", err)
	}
	status, etag := (signedPut{url: url, headers: headers, body: body}).put(t, ctx)
	if status != http.StatusOK {
		t.Fatalf("part PUT status = %d", status)
	}
	if _, err := h.CompleteMultipartUpload(ctx, multiparth.CompleteArgs{
		UploadID: sess.UploadID, Parts: []multiparth.PartETag{{PartNumber: 1, ETag: etag, ChecksumValue: partSum}},
	}); err != nil {
		t.Fatalf("CompleteMultipartUpload: %v", err)
	}
	return sess
}

// abortDebts counts the debts owed to abort the storage upload storageUploadID.
func (v versionedFixture) abortDebts(t *testing.T, storageUploadID string) int {
	t.Helper()
	var n int
	if err := v.pool.QueryRow(v.ctx,
		`SELECT count(*) FROM pending_multipart_aborts WHERE storage_upload_id = $1`, storageUploadID).Scan(&n); err != nil {
		t.Fatalf("count abort debts: %v", err)
	}
	return n
}

// versionExists reports whether the version row id is there, in any state.
func (v versionedFixture) versionExists(t *testing.T, id uuid.UUID) bool {
	t.Helper()
	var n int
	if err := v.pool.QueryRow(v.ctx, `SELECT count(*) FROM object_versions WHERE id = $1`, id).Scan(&n); err != nil {
		t.Fatalf("count versions: %v", err)
	}
	return n == 1
}

func TestUploadingAKeyTwiceByMultipartMakesTwoVersions(t *testing.T) {
	t.Parallel()
	v := seedVersionedFixture(t)
	mp := multipartVersionHandler(t, v)

	first, second := []byte("first multipart version"), []byte("second multipart version, longer")
	created := uploadMultipart(t, v.ctx, mp, v.f, first)
	if created.VersionID != uuid.Nil() {
		t.Fatalf("the first upload's session names version %v, want none: it creates the object", created.VersionID)
	}
	objectID := created.ObjectID
	next := uploadMultipart(t, v.ctx, mp, v.f, second)
	if next.ObjectID != objectID || next.VersionID == uuid.Nil() {
		t.Fatalf("the second upload's session is of object %v version %v, want a new version of %v", next.ObjectID, next.VersionID, objectID)
	}

	versions := objectVersions(t, v.ctx, v.pool, objectID)
	if len(versions) != 2 {
		t.Fatalf("versions = %+v, want two", versions)
	}
	older, current := versions[0], versions[1]
	if current.id != next.VersionID || v.currentVersion(t, objectID) != next.VersionID {
		t.Fatalf("current version %v, newest %v; want the second upload's %v", v.currentVersion(t, objectID), current.id, next.VersionID)
	}
	if older.storageKey == "" || older.storageKey == current.storageKey || current.storageKey != next.Path.String() {
		t.Fatalf("version keys %q and %q, want two distinct keys, the newer the session's %q", older.storageKey, current.storageKey, next.Path)
	}
	for _, row := range versions {
		if row.state != string(statemachine.StateAvailable) {
			t.Errorf("version %v is %s, want AVAILABLE", row.id, row.state)
		}
	}
	if got := download(t, v.ctx, v.h, v.f, objectID); !bytes.Equal(got, second) {
		t.Fatalf("the current version serves %q, want the second upload's bytes", got)
	}
	if v.store.etag(t, v.ctx, mustStoredPath(t, v.f, older.storageKey)) == "" {
		t.Error("the first version's bytes are gone")
	}
	// The object carries the current version's composite, over its parts.
	var sum string
	var partSize *int64
	if err := v.pool.QueryRow(v.ctx, `SELECT checksum, checksum_part_size_bytes FROM objects WHERE id = $1`, objectID).
		Scan(&sum, &partSize); err != nil {
		t.Fatalf("read the object's checksum: %v", err)
	}
	if sum == "" || partSize == nil || *partSize != next.PartSizeBytes {
		t.Fatalf("object checksum %q over parts of %v, want the version's composite over %d", sum, partSize, next.PartSizeBytes)
	}

	// With versioning off, the key stays taken.
	mustExec(t, v.ctx, v.pool, `UPDATE buckets SET versioning_enabled = false WHERE name = $1`, v.f.bucket)
	_, err := mp.InitiateMultipartUpload(v.ctx, multiparth.InitiateArgs{
		Collection: v.f.collection, Key: versionUploadKey, ContentType: urlKeyContentType,
		SizeHint: int64(len(first)), ChecksumAlgo: checksum.SHA256,
	})
	if connect.CodeOf(err) != connect.CodeAlreadyExists {
		t.Fatalf("a multipart upload to a taken key in an unversioned bucket = %v, want AlreadyExists", err)
	}
}

// Aborting a version's upload discards the version and owes its key, with
// the storage upload aborted already; the version's expiry, or the object's
// delete, discards it and owes the storage upload's abort too.
func TestAVersionsMultipartUploadEndsWithItsDebts(t *testing.T) {
	t.Parallel()
	v := seedVersionedFixture(t)
	mp := multipartVersionHandler(t, v)
	reconciler := worker.NewReconcilerV2(statemachine.New(v.pool),
		adapters.NewReconcilerProbe(sqlc.New(v.pool), v.store.objects),
		worker.ReconcilerV2Config{PendingGraceTTL: time.Second, SettleGrace: time.Second, Events: worker.NewEventRecorder(zap.NewNop())},
		zap.NewNop())
	first := []byte("first")
	objectID := uploadMultipart(t, v.ctx, mp, v.f, first).ObjectID

	aborted := initiate(t, v.ctx, mp, v.f, []byte("aborted"))
	if err := mp.AbortMultipartUpload(v.ctx, aborted.UploadID, multiparth.SessionRef{}); err != nil {
		t.Fatalf("AbortMultipartUpload: %v", err)
	}
	if v.versionExists(t, aborted.VersionID) {
		t.Fatal("the aborted upload's version is still there")
	}
	if n := v.debts(t, aborted.Path.String()); n != 1 {
		t.Errorf("purge debts for the aborted version's key = %d, want 1", n)
	}
	if n := v.abortDebts(t, aborted.StorageUploadID); n != 0 {
		t.Errorf("abort debts for an upload the abort aborted = %d, want 0", n)
	}

	expired := initiate(t, v.ctx, mp, v.f, []byte("expired"))
	v.expirePending(t)
	runTick(t, v.ctx, reconciler)
	if v.versionExists(t, expired.VersionID) {
		t.Fatal("the expired upload's version is still there")
	}
	if n := v.debts(t, expired.Path.String()); n != 1 {
		t.Errorf("purge debts for the expired version's key = %d, want 1", n)
	}
	if n := v.abortDebts(t, expired.StorageUploadID); n != 1 {
		t.Errorf("abort debts for the expired upload = %d, want 1", n)
	}
	if got := download(t, v.ctx, v.h, v.f, objectID); !bytes.Equal(got, first) {
		t.Fatalf("after discarded versions the object serves %q, want %q", got, first)
	}

	inFlight := initiate(t, v.ctx, mp, v.f, []byte("in flight"))
	mustExec(t, v.ctx, v.pool, `DELETE FROM objects WHERE id = $1`, objectID)
	if n := v.debts(t, inFlight.Path.String()); n != 1 {
		t.Errorf("purge debts for the in-flight version's key = %d, want 1", n)
	}
	if n := v.abortDebts(t, inFlight.StorageUploadID); n != 1 {
		t.Errorf("abort debts for the in-flight upload = %d, want 1", n)
	}
}
