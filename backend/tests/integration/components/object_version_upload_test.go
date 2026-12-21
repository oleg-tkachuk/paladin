//go:build integration

package components

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"net/http"
	"testing"
	"time"
	"uuid"

	"connectrpc.com/connect/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/checksum"
	"github.com/oleg-tkachuk/paladin/backend/internal/eventingest"
	"github.com/oleg-tkachuk/paladin/backend/internal/presignttl"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
	"github.com/oleg-tkachuk/paladin/backend/internal/storage/storagepath"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
	"github.com/oleg-tkachuk/paladin/backend/internal/uploadpolicy"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
)

// A second upload of a key in a versioned bucket is a new version of the
// object under a key of its own (ADR-0054, stage 2a): neither URL can write
// over the other version's bytes, and the version promoted last is current.

const (
	// versionUploadKey is the object key both uploads name.
	versionUploadKey = "doc.txt"
	// versionUploadMaxSize is the single-request upload cap of the test's
	// handler: far above the bodies it sends.
	versionUploadMaxSize = 1 << 20
	// versionUploadSubject is the caller the uploads are made as.
	versionUploadSubject = "uploader"
)

// versionUploadHandler is the data plane's object handler over the test
// database and bucket, with the new-version upload path wired as the server
// wires it.
func versionUploadHandler(t *testing.T, pool *pgxpool.Pool, st objecth.Storage) *objecth.Handler {
	t.Helper()
	ttl, err := presignttl.New(urlKeyTTL, urlKeyTTL, urlKeyTTL, urlKeyTTL)
	if err != nil {
		t.Fatal(err)
	}
	q := sqlc.New(pool)
	objects := adapters.NewObjectRepo(q, pool)
	versions := adapters.NewObjectVersionRepo(q)
	sm := statemachine.New(pool)
	h := objecth.NewHandler(objects, st, allowAll{}, nil, sm, objecth.PresignConfig{
		TTL:    ttl,
		Limits: uploadpolicy.Limits{MaxObjectSize: versionUploadMaxSize},
	})
	h.SetVersionHandler(objecth.NewVersionHandler(objects, versions))
	h.SetVersionUploads(versions, sm)
	h.SetVersionRepoints(sm)
	h.SetEventProducer(worker.NewEventRecorder(zap.NewNop()))
	h.SetLogger(zap.NewNop())
	return h
}

// register signs an upload of body at versionUploadKey.
func register(t *testing.T, ctx context.Context, h *objecth.Handler, f fixture, body []byte) *objecth.UploadObjectOutput {
	t.Helper()
	sum := sha256.Sum256(body)
	out, err := h.UploadObject(ctx, objecth.UploadObjectInput{
		Collection: f.collection, Key: versionUploadKey, ContentType: urlKeyContentType,
		SizeBytes: int64(len(body)), ChecksumAlgo: checksum.SHA256,
		ChecksumValue: base64.StdEncoding.EncodeToString(sum[:]),
	})
	if err != nil {
		t.Fatalf("UploadObject: %v", err)
	}
	return out
}

// putThrough PUTs body through the URL out signed and returns its ETag.
func putThrough(t *testing.T, ctx context.Context, out *objecth.UploadObjectOutput, body []byte) string {
	t.Helper()
	status, etag := (signedPut{url: out.URL, headers: out.Headers, body: body}).put(t, ctx)
	if status != http.StatusOK {
		t.Fatalf("signed PUT status = %d", status)
	}
	return etag
}

// uploadThrough registers an upload of body at versionUploadKey, PUTs body
// through the URL it signs, and completes it.
func uploadThrough(t *testing.T, ctx context.Context, h *objecth.Handler, f fixture, body []byte) *objecth.UploadObjectOutput {
	t.Helper()
	out := register(t, ctx, h, f, body)
	putThrough(t, ctx, out, body)
	in := objecth.CompleteObjectInput{Collection: f.collection, ObjectID: out.Object.ObjectID.String()}
	if out.VersionID != uuid.Nil() {
		in.VersionID = out.VersionID.String()
	}
	if _, err := h.CompleteObject(ctx, in); err != nil {
		t.Fatalf("CompleteObject: %v", err)
	}
	return out
}

// download reads the object's current bytes through a download URL.
func download(t *testing.T, ctx context.Context, h *objecth.Handler, f fixture, objectID uuid.UUID) []byte {
	t.Helper()
	return downloadVersion(t, ctx, h, f, objectID, "")
}

// downloadVersion reads the bytes of the object's version versionID, the
// current one when empty, through a download URL.
func downloadVersion(t *testing.T, ctx context.Context, h *objecth.Handler, f fixture, objectID uuid.UUID, versionID string) []byte {
	t.Helper()
	out, err := h.DownloadObject(ctx, f.collection, objectID.String(), versionID, urlKeyTTL, "", false)
	if err != nil {
		t.Fatalf("DownloadObject: %v", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, out.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range out.Headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	got, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET status %d: %v", resp.StatusCode, err)
	}
	return got
}

type versionRow struct {
	id         uuid.UUID
	storageKey string
	state      string
}

func objectVersions(t *testing.T, ctx context.Context, pool *pgxpool.Pool, objectID uuid.UUID) []versionRow {
	t.Helper()
	rows, err := pool.Query(ctx,
		`SELECT id, storage_key, state FROM object_versions WHERE object_id = $1 ORDER BY created_at, id`, objectID)
	if err != nil {
		t.Fatalf("read versions: %v", err)
	}
	defer rows.Close()
	var out []versionRow
	for rows.Next() {
		var v versionRow
		var key *string
		if err := rows.Scan(&v.id, &key, &v.state); err != nil {
			t.Fatalf("scan version: %v", err)
		}
		if key != nil {
			v.storageKey = *key
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestUploadingAKeyTwiceInAVersionedBucketMakesTwoVersions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)
	mustExec(t, ctx, pool, `UPDATE buckets SET versioning_enabled = true WHERE name = $1`, f.bucket)
	store := startURLKeyStore(t, ctx, f)
	h := versionUploadHandler(t, pool, store.objects)
	ctx = auth.WithPrincipal(ctx, &auth.Principal{Subject: versionUploadSubject, TenantID: f.tenantID})

	first, second := []byte("first version"), []byte("second version, longer")
	created := uploadThrough(t, ctx, h, f, first)
	if created.VersionID != uuid.Nil() {
		t.Fatalf("the first upload answered version %v, want none: it creates the object", created.VersionID)
	}
	objectID := created.Object.ObjectID
	next := uploadThrough(t, ctx, h, f, second)
	if next.Object.ObjectID != objectID || next.VersionID == uuid.Nil() {
		t.Fatalf("the second upload answered object %v version %v, want a new version of %v", next.Object.ObjectID, next.VersionID, objectID)
	}

	versions := objectVersions(t, ctx, pool, objectID)
	if len(versions) != 2 {
		t.Fatalf("versions = %+v, want two", versions)
	}
	older, current := versions[0], versions[1]
	if current.id != next.VersionID {
		t.Errorf("the newest version is %v, want the second upload's %v", current.id, next.VersionID)
	}
	if older.storageKey == "" || current.storageKey == "" || older.storageKey == current.storageKey {
		t.Fatalf("version keys %q and %q, want two distinct keys", older.storageKey, current.storageKey)
	}
	for _, v := range versions {
		if v.state != string(statemachine.StateAvailable) {
			t.Errorf("version %v is %s, want AVAILABLE", v.id, v.state)
		}
	}
	var objectKey string
	var currentID uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT storage_key, current_version_id FROM objects WHERE id = $1`, objectID).
		Scan(&objectKey, &currentID); err != nil {
		t.Fatalf("read the object: %v", err)
	}
	if objectKey != current.storageKey || currentID != current.id {
		t.Fatalf("object at %q, current %v; want the second version's key %q and id %v", objectKey, currentID, current.storageKey, current.id)
	}
	if got := download(t, ctx, h, f, objectID); !bytes.Equal(got, second) {
		t.Fatalf("the current version serves %q, want the second upload's bytes", got)
	}

	// The first version's bytes are where they were, under its own key.
	if store.etag(t, ctx, mustStoredPath(t, f, older.storageKey)) == "" {
		t.Error("the first version's bytes are gone")
	}

	// With versioning off, the key stays taken.
	mustExec(t, ctx, pool, `UPDATE buckets SET versioning_enabled = false WHERE name = $1`, f.bucket)
	_, err := h.UploadObject(ctx, objecth.UploadObjectInput{
		Collection: f.collection, Key: versionUploadKey, ContentType: urlKeyContentType,
		ChecksumAlgo: checksum.SHA256, ChecksumValue: base64.StdEncoding.EncodeToString(emptySHA256()),
	})
	if connect.CodeOf(err) != connect.CodeAlreadyExists {
		t.Fatalf("an upload to a taken key in an unversioned bucket = %v, want AlreadyExists", err)
	}

	// Deleting the object owes the noncurrent version's key to the drainer:
	// the current key is the object's own debt.
	mustExec(t, ctx, pool, `DELETE FROM objects WHERE id = $1`, objectID)
	var owed int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM pending_purges WHERE object_id = $1 AND storage_key = $2 AND writable_until IS NOT NULL`,
		objectID, older.storageKey).Scan(&owed); err != nil {
		t.Fatalf("read purge debts: %v", err)
	}
	if owed != 1 {
		t.Errorf("purge debts for the noncurrent version's key = %d, want 1", owed)
	}
}

// mustStoredPath is the bucket path a row records as stored.
func mustStoredPath(t *testing.T, f fixture, stored string) storagepath.Path {
	t.Helper()
	p, err := storagepath.StoredPath(f.tenantID, stored)
	if err != nil {
		t.Fatalf("stored path %q: %v", stored, err)
	}
	return p
}

func emptySHA256() []byte {
	sum := sha256.Sum256(nil)
	return sum[:]
}

// Bytes written before versioning was turned on belong to no version: the
// promote of the first new version records them as one, older than it, so
// neither key is left owned by no row.
func TestANewVersionKeepsBytesWrittenBeforeVersioningAsAVersion(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)
	store := startURLKeyStore(t, ctx, f)
	h := versionUploadHandler(t, pool, store.objects)
	ctx = auth.WithPrincipal(ctx, &auth.Principal{Subject: versionUploadSubject, TenantID: f.tenantID})

	created := uploadThrough(t, ctx, h, f, []byte("before versioning"))
	objectID := created.Object.ObjectID
	if v := objectVersions(t, ctx, pool, objectID); len(v) != 0 {
		t.Fatalf("an unversioned upload recorded versions %+v", v)
	}
	original := scanKey(t, ctx, pool, `SELECT storage_key FROM objects WHERE id = $1`, objectID)

	mustExec(t, ctx, pool, `UPDATE buckets SET versioning_enabled = true WHERE name = $1`, f.bucket)
	second := []byte("after versioning")
	next := uploadThrough(t, ctx, h, f, second)

	versions := objectVersions(t, ctx, pool, objectID)
	if len(versions) != 2 {
		t.Fatalf("versions = %+v, want the earlier bytes and the new version", versions)
	}
	if versions[0].storageKey != original {
		t.Errorf("the older version is at %q, want the bytes written before versioning, %q", versions[0].storageKey, original)
	}
	if versions[1].id != next.VersionID {
		t.Errorf("the newest version is %v, want %v", versions[1].id, next.VersionID)
	}
	if got := download(t, ctx, h, f, objectID); !bytes.Equal(got, second) {
		t.Fatalf("the current version serves %q, want %q", got, second)
	}
}

// objects.storage_key moves only to the current version's key, and only off
// a key a version of the object holds (migration 155).
func TestObjectStorageKeyMovesOnlyToTheCurrentVersion(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)
	objectID := insertObject(t, ctx, pool, f.tenantID, f.collectionID, "moved.txt", f.tenantID.String()+"/_old/moved.txt")
	addVersion := func(key string) uuid.UUID {
		id := uuid.NewV7()
		mustExec(t, ctx, pool, `INSERT INTO object_versions (id, tenant_id, object_id, storage_key) VALUES ($1, $2, $3, $4)`,
			id, f.tenantID, objectID, key)
		return id
	}
	newKey := f.tenantID.String() + "/_new/moved.txt"
	current := addVersion(newKey)

	// The key it leaves is owned by no version: refused.
	_, err := pool.Exec(ctx, `UPDATE objects SET storage_key = $2, current_version_id = $3 WHERE id = $1`, objectID, newKey, current)
	pgError(t, err, sqlStateCheckViolation, storageKeyWrittenOnce)

	addVersion(f.tenantID.String() + "/_old/moved.txt")
	// A key that is not the current version's: refused.
	_, err = pool.Exec(ctx, `UPDATE objects SET storage_key = storage_key || '-x', current_version_id = $2 WHERE id = $1`, objectID, current)
	pgError(t, err, sqlStateCheckViolation, storageKeyWrittenOnce)

	if _, err := pool.Exec(ctx, `UPDATE objects SET storage_key = $2, current_version_id = $3 WHERE id = $1`, objectID, newKey, current); err != nil {
		t.Fatalf("a move to the current version's key was refused: %v", err)
	}
}

// versionedFixture is a tenant whose collection's bucket has versioning on,
// with a handler over it acting as the uploader.
type versionedFixture struct {
	f     fixture
	pool  *pgxpool.Pool
	store urlKeyStore
	h     *objecth.Handler
	ctx   context.Context
}

func seedVersionedFixture(t *testing.T) versionedFixture {
	t.Helper()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)
	mustExec(t, ctx, pool, `UPDATE buckets SET versioning_enabled = true WHERE name = $1`, f.bucket)
	store := startURLKeyStore(t, ctx, f)
	return versionedFixture{
		f: f, pool: pool, store: store, h: versionUploadHandler(t, pool, store.objects),
		ctx: auth.WithPrincipal(ctx, &auth.Principal{Subject: versionUploadSubject, TenantID: f.tenantID}),
	}
}

// versionKey is the storage key a version registered.
func (v versionedFixture) versionKey(t *testing.T, id uuid.UUID) string {
	t.Helper()
	return scanKey(t, v.ctx, v.pool, `SELECT storage_key FROM object_versions WHERE id = $1`, id)
}

// expirePending backdates the URLs of every PENDING version past the
// reconciler's grace.
func (v versionedFixture) expirePending(t *testing.T) {
	t.Helper()
	mustExec(t, v.ctx, v.pool, `UPDATE object_versions SET presign_expires_at = now() - interval '1 hour' WHERE state = 'PENDING'`)
}

// debts counts the purge debts for key that announce nothing.
func (v versionedFixture) debts(t *testing.T, key string) int {
	t.Helper()
	var n int
	if err := v.pool.QueryRow(v.ctx,
		`SELECT count(*) FROM pending_purges WHERE storage_key = $1 AND writable_until IS NOT NULL`, key).Scan(&n); err != nil {
		t.Fatalf("count purge debts: %v", err)
	}
	return n
}

func (v versionedFixture) currentVersion(t *testing.T, objectID uuid.UUID) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := v.pool.QueryRow(v.ctx, `SELECT current_version_id FROM objects WHERE id = $1`, objectID).Scan(&id); err != nil {
		t.Fatalf("read the current version: %v", err)
	}
	return id
}

// A PENDING version whose URL expired is settled by the reconciler from the
// store's answer: no bytes discard it and owe its key; bytes promote it. An
// object deleted with a version still PENDING owes that version's key.
func TestReconcilerSettlesExpiredPendingVersions(t *testing.T) {
	t.Parallel()
	v := seedVersionedFixture(t)
	reconciler := worker.NewReconcilerV2(statemachine.New(v.pool),
		adapters.NewReconcilerProbe(sqlc.New(v.pool), v.store.objects),
		worker.ReconcilerV2Config{PendingGraceTTL: time.Second, SettleGrace: time.Second, Events: worker.NewEventRecorder(zap.NewNop())},
		zap.NewNop())

	first := []byte("first")
	objectID := uploadThrough(t, v.ctx, v.h, v.f, first).Object.ObjectID

	lost := register(t, v.ctx, v.h, v.f, []byte("never written"))
	lostKey := v.versionKey(t, lost.VersionID)
	v.expirePending(t)
	runTick(t, v.ctx, reconciler)
	if rows := objectVersions(t, v.ctx, v.pool, objectID); len(rows) != 1 {
		t.Fatalf("versions = %+v, want the expired one discarded", rows)
	}
	if n := v.debts(t, lostKey); n != 1 {
		t.Errorf("purge debts for the discarded version's key = %d, want 1", n)
	}
	if got := download(t, v.ctx, v.h, v.f, objectID); !bytes.Equal(got, first) {
		t.Fatalf("after a discarded version the object serves %q, want %q", got, first)
	}

	written := []byte("written, never completed")
	uncompleted := register(t, v.ctx, v.h, v.f, written)
	putThrough(t, v.ctx, uncompleted, written)
	v.expirePending(t)
	runTick(t, v.ctx, reconciler)
	if got := v.currentVersion(t, objectID); got != uncompleted.VersionID {
		t.Fatalf("current version %v, want the reconciler's promote of %v", got, uncompleted.VersionID)
	}
	if got := download(t, v.ctx, v.h, v.f, objectID); !bytes.Equal(got, written) {
		t.Fatalf("the promoted version serves %q, want %q", got, written)
	}

	pending := register(t, v.ctx, v.h, v.f, []byte("in flight"))
	pendingKey := v.versionKey(t, pending.VersionID)
	mustExec(t, v.ctx, v.pool, `DELETE FROM objects WHERE id = $1`, objectID)
	if n := v.debts(t, pendingKey); n != 1 {
		t.Errorf("purge debts for the in-flight version's key = %d, want 1", n)
	}
}

// The storage event at a version's key promotes it, as CompleteObject does.
func TestAStorageEventPromotesANewVersion(t *testing.T) {
	t.Parallel()
	v := seedVersionedFixture(t)
	q := sqlc.New(v.pool)
	sm := statemachine.New(v.pool)
	ingest := &eventingest.PromoteHandler{
		Lookup: q, Transitioner: sm, Versions: q, VersionPromoter: sm,
		Events: worker.NewEventRecorder(zap.NewNop()), Logger: zap.NewNop(),
	}

	objectID := uploadThrough(t, v.ctx, v.h, v.f, []byte("first")).Object.ObjectID
	second := []byte("second, by its event")
	next := register(t, v.ctx, v.h, v.f, second)
	etag := putThrough(t, v.ctx, next, second)

	err := ingest.Handle(v.ctx, eventingest.CloudEvent{
		ID: uuid.NewV7().String(), Type: eventingest.EventTypeUploaded,
		SubjectFields: eventingest.SubjectFields{
			TenantID: v.f.tenantID.String(), Collection: v.f.collection, Key: versionUploadKey,
			StoragePath: v.versionKey(t, next.VersionID), Bucket: v.f.bucket,
			Etag: etag, SizeBytes: int64(len(second)),
		},
	})
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if got := v.currentVersion(t, objectID); got != next.VersionID {
		t.Fatalf("current version %v, want the event's %v", got, next.VersionID)
	}
	if got := download(t, v.ctx, v.h, v.f, objectID); !bytes.Equal(got, second) {
		t.Fatalf("the object serves %q, want %q", got, second)
	}
}
