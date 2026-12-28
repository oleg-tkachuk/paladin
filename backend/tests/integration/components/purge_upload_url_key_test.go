//go:build integration

package components

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	"github.com/oleg-tkachuk/paladin/backend/internal/checksum"
	"github.com/oleg-tkachuk/paladin/backend/internal/config"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
	"github.com/oleg-tkachuk/paladin/backend/internal/storage/s3adapter"
	"github.com/oleg-tkachuk/paladin/backend/internal/storage/storagepath"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
)

// A deleted object's upload URL can still write its key until it expires
// (ADR-0051, amendment of 2026-11-28). The delete owes the key to the purge
// drainer, which deletes it once the URL has expired by the write-settle
// grace. The key was the deleted row's own (ADR-0052): a newer object at the
// path has a key of its own, so nothing a newer row holds is deleted.

const (
	// urlKeyPath is the path the deleted object and its successor share; each
	// row's bytes are at a key of its own under it (urlKeyRowPath).
	urlKeyPath = "k-url"
	// urlKeyTTL is how long the test's upload URLs are valid: long enough
	// that each PUT through one lands before it expires.
	urlKeyTTL = 10 * time.Minute
	// urlKeySettleGrace is the drainer's write-settle grace in these tests.
	urlKeySettleGrace = time.Minute
	// urlKeyContentType is the content type every test upload is signed with.
	urlKeyContentType = "application/octet-stream"
	// urlKeyBatch is the claim size of the workers these tests drive. A
	// zero would make the hard deleter's sweep loop on an empty claim.
	urlKeyBatch = 10
)

// urlKeyStore is a SeaweedFS bucket registered under the fixture's backend
// and bucket names, so the drainer's storage calls reach it.
type urlKeyStore struct {
	f       fixture
	objects *s3adapter.ObjectRouter
	// multipart is the same store's multipart uploads.
	multipart *s3adapter.MultipartRouter
	registry  *s3adapter.BackendRegistry
}

func startURLKeyStore(t *testing.T, ctx context.Context, f fixture) urlKeyStore {
	t.Helper()
	ep, ak, sk := startS3(t)
	reg := s3adapter.NewBackendRegistry(config.Storage{Backends: map[string]config.StorageBackend{f.backend: {
		Region: "us-east-1", Endpoint: ep, PublicEndpoint: ep, ForcePathStyle: true,
		Auth: config.StorageBackendAuth{Mode: config.AuthModeStaticKeys, AccessKey: ak, SecretKey: sk},
	}}})
	if err := s3adapter.NewProvisionerRouter(reg).CreateBucket(ctx, f.backend, f.bucket, ""); err != nil {
		t.Fatalf("create bucket: %v", err)
	}
	return urlKeyStore{f: f, objects: s3adapter.NewObjectRouter(reg), multipart: s3adapter.NewMultipartRouter(reg), registry: reg}
}

// signedPut is an upload URL Paladin signed for body at urlKeyPath.
type signedPut struct {
	url     string
	headers map[string]string
	body    []byte
	expires time.Time
}

// urlKeyRowPath is where the row id's bytes are: a key of its own under
// urlKeyPath, as every new row's (ADR-0052).
func urlKeyRowPath(f fixture, id uuid.UUID) storagepath.Path {
	p, err := storagepath.RowPath(f.tenantID, id, urlKeyPath)
	if err != nil {
		panic(err)
	}
	return p
}

func (s urlKeyStore) sign(t *testing.T, ctx context.Context, path storagepath.Path, body []byte) signedPut {
	t.Helper()
	sum := sha256.Sum256(body)
	u, h, exp, err := s.objects.PresignPut(ctx, objecth.PresignPutArgs{
		BackendID: s.f.backend, Path: path, Bucket: s.f.bucket, ContentType: urlKeyContentType,
		SizeBytes: int64(len(body)), ChecksumAlgo: checksum.SHA256,
		ChecksumValue: base64.StdEncoding.EncodeToString(sum[:]), TTL: urlKeyTTL,
	})
	if err != nil {
		t.Fatalf("presign put: %v", err)
	}
	return signedPut{url: u, headers: h, body: body, expires: exp}
}

// put sends the signed PUT and returns the store's status and ETag.
func (p signedPut) put(t *testing.T, ctx context.Context) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, p.url, bytes.NewReader(p.body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range p.headers {
		req.Header.Set(k, v)
	}
	req.ContentLength = int64(len(p.body))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("signed PUT: %v", err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode, resp.Header.Get("ETag")
}

// etag is the ETag the bucket holds at path, or "" when the key is gone.
func (s urlKeyStore) etag(t *testing.T, ctx context.Context, path storagepath.Path) string {
	t.Helper()
	etag, _, _, _, err := s.objects.Head(ctx, s.f.backend, s.f.bucket, path, "")
	if errors.Is(err, s3adapter.ErrObjectNotFound) {
		return ""
	}
	if err != nil {
		t.Fatalf("head: %v", err)
	}
	return etag
}

// insertUpload registers a PENDING upload of row id at urlKeyPath, its bytes
// at urlKeyRowPath, anchored to the fixture's bucket, its URL expiring at
// expires, as UploadObject does.
func insertUpload(t *testing.T, ctx context.Context, pool *pgxpool.Pool, f fixture, id uuid.UUID, expires time.Time) uuid.UUID {
	t.Helper()
	mustExec(t, ctx, pool, `
		INSERT INTO objects (id, tenant_id, collection_id, upload_bucket_id, path, storage_key, state,
		                     content_type, checksum_algorithm, presign_expires_at)
		SELECT $1, $2, c.id, c.bucket_id, $4, $7, 'PENDING', $5, 0, $6
		  FROM collections c WHERE c.tenant_id = $2 AND c.name = $3`,
		id, f.tenantID, f.collection, urlKeyPath, urlKeyContentType, expires, urlKeyRowPath(f, id).String())
	return id
}

// urlKeyDebt is the debt a delete left for the key its upload URL could
// write, and its expiry.
func urlKeyDebt(t *testing.T, ctx context.Context, pool *pgxpool.Pool, objectID uuid.UUID) (uuid.UUID, time.Time, bool) {
	t.Helper()
	var id uuid.UUID
	var until time.Time
	err := pool.QueryRow(ctx,
		`SELECT id, writable_until FROM pending_purges WHERE object_id = $1 AND writable_until IS NOT NULL`,
		objectID).Scan(&id, &until)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.UUID{}, time.Time{}, false
	}
	if err != nil {
		t.Fatalf("read the debt: %v", err)
	}
	return id, until, true
}

// expireURLKeyDebt moves the debt's URL expiry to ago before now.
func expireURLKeyDebt(t *testing.T, ctx context.Context, pool *pgxpool.Pool, debt uuid.UUID, ago time.Duration) {
	t.Helper()
	mustExec(t, ctx, pool, `UPDATE pending_purges
		   SET writable_until = now() - make_interval(secs => $2), next_attempt_at = now()
		 WHERE id = $1`, debt, ago.Seconds())
}

func urlKeyDrainer(pool *pgxpool.Pool, storage worker.StorageDeleter) *worker.PurgeDrainer {
	return &worker.PurgeDrainer{
		Pool: pool, Q: sqlc.New(pool), Storage: storage, BatchSize: urlKeyBatch, MaxBackoff: time.Hour,
		WriteSettleGrace: urlKeySettleGrace, Events: worker.NewEventRecorder(zap.NewNop()), Logger: zap.NewNop(),
	}
}

// The upload of a discarded object goes on through its URL after the discard.
// The bytes it writes belong to no row; the drainer leaves the key while the
// URL can write and deletes it once the URL has expired by the grace.
func TestPurgeDrainerDeletesWhatADeletedObjectsURLWroteAfterItExpired(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)
	store := startURLKeyStore(t, ctx, f)
	id := uuid.NewV7()
	key := urlKeyRowPath(f, id)
	url := store.sign(t, ctx, key, []byte("written after the delete"))
	insertUpload(t, ctx, pool, f, id, url.expires)

	// CompleteObject discards an upload whose bytes broke its registration,
	// while its URL is still live.
	if err := statemachine.New(pool).DiscardFailed(ctx, id, statemachine.FailedContentMismatch); err != nil {
		t.Fatalf("discard: %v", err)
	}
	debt, until, ok := urlKeyDebt(t, ctx, pool, id)
	if !ok {
		t.Fatal("the discard left no debt for the key its URL can still write")
	}
	if !until.Equal(url.expires) {
		t.Errorf("the debt is owed until %v, want the URL's expiry %v", until, url.expires)
	}

	d := urlKeyDrainer(pool, store.objects)
	if err := d.Sweep(ctx); err != nil {
		t.Fatalf("sweep while the URL is live: %v", err)
	}
	if got := purgeRowCount(t, ctx, pool, debt); got != 1 {
		t.Fatalf("debt rows = %d while the URL can still write, want 1", got)
	}

	if status, _ := url.put(t, ctx); status != http.StatusOK {
		t.Fatalf("PUT through the deleted object's URL answered %d, want 200", status)
	}
	if store.etag(t, ctx, key) == "" {
		t.Fatal("the PUT left nothing under the key")
	}

	// Expired, but a PUT the store accepted before may still be landing.
	expireURLKeyDebt(t, ctx, pool, debt, urlKeySettleGrace/2)
	if err := d.Sweep(ctx); err != nil {
		t.Fatalf("sweep within the grace: %v", err)
	}
	if got := purgeRowCount(t, ctx, pool, debt); got != 1 {
		t.Fatalf("debt rows = %d within the write-settle grace, want 1", got)
	}
	if store.etag(t, ctx, key) == "" {
		t.Fatal("the key was deleted within the write-settle grace")
	}

	expireURLKeyDebt(t, ctx, pool, debt, 2*urlKeySettleGrace)
	if err := d.Sweep(ctx); err != nil {
		t.Fatalf("sweep past the grace: %v", err)
	}
	if got := store.etag(t, ctx, key); got != "" {
		t.Errorf("the bytes the deleted object's URL wrote are still there (ETag %s)", got)
	}
	if got := purgeRowCount(t, ctx, pool, debt); got != 0 {
		t.Errorf("debt rows = %d after the key was deleted, want 0", got)
	}
	if got := purgedEventCount(t, ctx, pool, f.tenantID); got != 0 {
		t.Errorf("paladin.object.purged events = %d, want 0: the bytes were no object's", got)
	}
}

// A newer object at the path keeps its bytes: they are at a key of its own,
// so the deleted object's URL writes beside them and the drainer deletes only
// what that URL wrote, once it has expired.
func TestPurgeDrainerKeepsTheBytesOfANewerObjectAtThePath(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)
	store := startURLKeyStore(t, ctx, f)
	oldID := uuid.NewV7()
	oldKey := urlKeyRowPath(f, oldID)
	oldURL := store.sign(t, ctx, oldKey, []byte("the deleted object's bytes"))
	insertUpload(t, ctx, pool, f, oldID, oldURL.expires)

	repo := adapters.NewObjectRepo(sqlc.New(pool), pool)
	if err := repo.RunInTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return repo.HardDeleteTx(ctx, tx, f.tenantID, oldID, 0)
	}); err != nil {
		t.Fatalf("permanent delete: %v", err)
	}
	debt, _, ok := urlKeyDebt(t, ctx, pool, oldID)
	if !ok {
		t.Fatal("the permanent delete left no debt for the key its URL can still write")
	}

	newID := uuid.NewV7()
	newKey := urlKeyRowPath(f, newID)
	newURL := store.sign(t, ctx, newKey, []byte("the newer object's bytes"))
	insertUpload(t, ctx, pool, f, newID, newURL.expires)
	if status, _ := newURL.put(t, ctx); status != http.StatusOK {
		t.Fatalf("the newer object's PUT answered %d, want 200", status)
	}
	newETag := store.etag(t, ctx, newKey)
	mustExec(t, ctx, pool, `UPDATE objects SET state = 'AVAILABLE', placement_bucket_id = upload_bucket_id, etag = $2 WHERE id = $1`,
		newID, newETag)
	if status, _ := oldURL.put(t, ctx); status != http.StatusOK {
		t.Fatalf("the deleted object's PUT answered %d, want 200: its key is no other row's", status)
	}

	expireURLKeyDebt(t, ctx, pool, debt, 2*urlKeySettleGrace)
	if err := urlKeyDrainer(pool, store.objects).Sweep(ctx); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if got := store.etag(t, ctx, oldKey); got != "" {
		t.Errorf("what the deleted object's URL wrote is still there (ETag %s)", got)
	}
	if got := store.etag(t, ctx, newKey); got != newETag {
		t.Errorf("the newer object's key holds ETag %q after the drain, want %q", got, newETag)
	}
	if got := purgeRowCount(t, ctx, pool, debt); got != 0 {
		t.Errorf("debt rows = %d, want 0", got)
	}
}

// The drainer does not wait on a newer object at the path: not on its
// upload, not on a storage migration's move holding its row. Its key is its
// own, so the debt's key is deleted at once.
func TestPurgeDrainerDoesNotWaitOnANewerObjectAtThePath(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)
	oldID := insertUpload(t, ctx, pool, f, uuid.NewV7(), time.Now().Add(urlKeyTTL))
	mustExec(t, ctx, pool, `DELETE FROM objects WHERE id = $1`, oldID)
	debt, _, ok := urlKeyDebt(t, ctx, pool, oldID)
	if !ok {
		t.Fatal("the delete left no debt for the key its URL can still write")
	}
	newID := insertUpload(t, ctx, pool, f, uuid.NewV7(), time.Now().Add(urlKeyTTL))
	expireURLKeyDebt(t, ctx, pool, debt, 2*urlKeySettleGrace)

	move, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = move.Rollback(context.Background()) })
	if _, err := move.Exec(ctx, `SELECT 1 FROM objects WHERE id = $1 FOR KEY SHARE`, newID); err != nil {
		t.Fatalf("hold the row as a move does: %v", err)
	}
	deleter := &scriptedDeleter{}
	if err := urlKeyDrainer(pool, deleter).Sweep(ctx); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if deleter.calls != 1 {
		t.Errorf("storage deletes = %d, want 1: a newer row holds no key of the debt's", deleter.calls)
	}
	if got := purgeRowCount(t, ctx, pool, debt); got != 0 {
		t.Errorf("debt rows = %d, want 0", got)
	}
}

// Every delete of an object whose upload URL may still write its key owes the
// key, whichever path deletes it and whichever role it runs as; a row no URL
// of which can write — its anchor settled, or none ever signed — owes nothing.
func TestEveryDeleteOfAnAnchoredObjectOwesItsURLKey(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)
	sm := statemachine.New(pool)
	repo := adapters.NewObjectRepo(sqlc.New(pool), pool)
	live := time.Now().Add(urlKeyTTL)
	lapsed := time.Now().Add(-48 * time.Hour)

	cases := []struct {
		name    string
		expires time.Time
		prepare string
		del     func(t *testing.T, id uuid.UUID)
		owes    bool
	}{
		{name: "permanent delete", expires: live, owes: true,
			prepare: `UPDATE objects SET state = 'AVAILABLE', placement_bucket_id = upload_bucket_id WHERE id = $1`,
			del: func(t *testing.T, id uuid.UUID) {
				t.Helper()
				if err := repo.RunInTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
					return repo.HardDeleteTx(ctx, tx, f.tenantID, id, 0)
				}); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "trash expiry", expires: live, owes: true,
			prepare: `UPDATE objects SET state = 'DELETED', placement_bucket_id = upload_bucket_id,
			                 terminated_at = now() - interval '30 days' WHERE id = $1`,
			del: func(t *testing.T, id uuid.UUID) {
				t.Helper()
				hd := &worker.LifecycleHardDeleter{Q: sqlc.New(pool), Pool: pool, Storage: &scriptedDeleter{}, TTL: time.Hour, BatchSize: urlKeyBatch, Logger: zap.NewNop()}
				if err := hd.Sweep(ctx); err != nil {
					t.Fatal(err)
				}
				if !objectGone(t, ctx, pool, id) {
					t.Fatal("the trash expiry kept the row")
				}
			}},
		{name: "discard of a failed upload", expires: live, owes: true,
			del: func(t *testing.T, id uuid.UUID) {
				t.Helper()
				if err := sm.DiscardFailed(ctx, id, statemachine.FailedContentMismatch); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "discard of an expired upload", expires: lapsed, owes: true,
			del: func(t *testing.T, id uuid.UUID) {
				t.Helper()
				var anchor pgtype.UUID
				if err := pool.QueryRow(ctx, `SELECT upload_bucket_id FROM objects WHERE id = $1`, id).Scan(&anchor); err != nil {
					t.Fatal(err)
				}
				if ok, err := sm.DiscardExpired(ctx, id, anchor, time.Second, statemachine.FailedPresignExpired); err != nil || !ok {
					t.Fatalf("discard expired = %v, %v", ok, err)
				}
			}},
		{name: "delete as the data plane's role", expires: live, owes: true,
			del: func(t *testing.T, id uuid.UUID) {
				t.Helper()
				asRole(t, ctx, pool, appRole, &f.tenantID, func(tx pgx.Tx) {
					if _, err := tx.Exec(ctx, `DELETE FROM objects WHERE id = $1`, id); err != nil {
						t.Fatal(err)
					}
				})
			}},
		{name: "settled anchor", expires: live, owes: false,
			prepare: `UPDATE objects SET state = 'AVAILABLE', placement_bucket_id = upload_bucket_id,
			                 upload_bucket_id = NULL WHERE id = $1`,
			del: func(t *testing.T, id uuid.UUID) {
				t.Helper()
				mustExec(t, ctx, pool, `DELETE FROM objects WHERE id = $1`, id)
			}},
		{name: "no URL signed", owes: false,
			prepare: `UPDATE objects SET presign_expires_at = NULL WHERE id = $1`,
			del: func(t *testing.T, id uuid.UUID) {
				t.Helper()
				mustExec(t, ctx, pool, `DELETE FROM objects WHERE id = $1`, id)
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			expires := tc.expires
			if expires.IsZero() {
				expires = live
			}
			id := insertUpload(t, ctx, pool, f, uuid.NewV7(), expires)
			if tc.prepare != "" {
				mustExec(t, ctx, pool, tc.prepare, id)
			}
			tc.del(t, id)
			_, until, owes := urlKeyDebt(t, ctx, pool, id)
			if owes != tc.owes {
				t.Fatalf("owes the URL's key = %v, want %v", owes, tc.owes)
			}
			if owes && until.Sub(expires).Abs() > time.Millisecond {
				t.Errorf("owed until %v, want the URL's expiry %v", until, expires)
			}
			// Each case frees the path for the next.
			mustExec(t, ctx, pool, `DELETE FROM pending_purges WHERE object_id = $1`, id)
		})
	}
}
