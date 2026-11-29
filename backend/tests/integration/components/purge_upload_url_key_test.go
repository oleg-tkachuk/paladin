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
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
)

// A deleted object's upload URL can still write its key until it expires
// (ADR-0051, amendment of 2026-11-28). The delete owes the key to the purge
// drainer, which deletes it once the URL has expired by the write-settle
// grace, unless a newer object owns the key in that bucket.

const (
	// urlKeyPath is the path the deleted object and its successor share.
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
	return urlKeyStore{f: f, objects: s3adapter.NewObjectRouter(reg)}
}

// signedPut is an upload URL Paladin signed for body at urlKeyPath.
type signedPut struct {
	url     string
	headers map[string]string
	body    []byte
	expires time.Time
}

func (s urlKeyStore) sign(t *testing.T, ctx context.Context, body []byte) signedPut {
	t.Helper()
	sum := sha256.Sum256(body)
	u, h, exp, err := s.objects.PresignPut(ctx, objecth.PresignPutArgs{
		BackendID: s.f.backend, TenantID: s.f.tenantID, Bucket: s.f.bucket,
		Collection: s.f.collection, Key: urlKeyPath, ContentType: urlKeyContentType,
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

// etag is the ETag the bucket holds at urlKeyPath, or "" when the key is gone.
func (s urlKeyStore) etag(t *testing.T, ctx context.Context) string {
	t.Helper()
	etag, _, _, _, err := s.objects.Head(ctx, s.f.backend, s.f.bucket, s.f.tenantID, s.f.collection, urlKeyPath, "")
	if errors.Is(err, s3adapter.ErrObjectNotFound) {
		return ""
	}
	if err != nil {
		t.Fatalf("head: %v", err)
	}
	return etag
}

// insertUpload registers a PENDING upload at urlKeyPath anchored to the
// fixture's bucket, its URL expiring at expires, as UploadObject does.
func insertUpload(t *testing.T, ctx context.Context, pool *pgxpool.Pool, f fixture, expires time.Time) uuid.UUID {
	t.Helper()
	id := uuid.NewV7()
	mustExec(t, ctx, pool, `
		INSERT INTO objects (id, tenant_id, collection_id, upload_bucket_id, path, state,
		                     content_type, checksum_algorithm, presign_expires_at)
		SELECT $1, $2, c.id, c.bucket_id, $4, 'PENDING', $5, 0, $6
		  FROM collections c WHERE c.tenant_id = $2 AND c.name = $3`,
		id, f.tenantID, f.collection, urlKeyPath, urlKeyContentType, expires)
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
	url := store.sign(t, ctx, []byte("written after the delete"))
	id := insertUpload(t, ctx, pool, f, url.expires)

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
	if store.etag(t, ctx) == "" {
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
	if store.etag(t, ctx) == "" {
		t.Fatal("the key was deleted within the write-settle grace")
	}

	expireURLKeyDebt(t, ctx, pool, debt, 2*urlKeySettleGrace)
	if err := d.Sweep(ctx); err != nil {
		t.Fatalf("sweep past the grace: %v", err)
	}
	if got := store.etag(t, ctx); got != "" {
		t.Errorf("the bytes the deleted object's URL wrote are still there (ETag %s)", got)
	}
	if got := purgeRowCount(t, ctx, pool, debt); got != 0 {
		t.Errorf("debt rows = %d after the key was deleted, want 0", got)
	}
	if got := purgedEventCount(t, ctx, pool, f.tenantID); got != 0 {
		t.Errorf("paladin.object.purged events = %d, want 0: the bytes were no object's", got)
	}
}

// A newer object that took the path keeps its bytes. On SeaweedFS the deleted
// object's URL cannot overwrite them (If-None-Match: *), and the drainer
// settles the debt without a delete once the URL has expired.
func TestPurgeDrainerKeepsTheBytesOfANewerObjectAtTheKey(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)
	store := startURLKeyStore(t, ctx, f)
	oldURL := store.sign(t, ctx, []byte("the deleted object's bytes"))
	oldID := insertUpload(t, ctx, pool, f, oldURL.expires)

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

	newURL := store.sign(t, ctx, []byte("the newer object's bytes"))
	newID := insertUpload(t, ctx, pool, f, newURL.expires)
	if status, _ := newURL.put(t, ctx); status != http.StatusOK {
		t.Fatalf("the newer object's PUT answered %d, want 200", status)
	}
	newETag := store.etag(t, ctx)
	mustExec(t, ctx, pool, `UPDATE objects SET state = 'AVAILABLE', placement_bucket_id = upload_bucket_id, etag = $2 WHERE id = $1`,
		newID, newETag)

	if status, _ := oldURL.put(t, ctx); status != http.StatusPreconditionFailed {
		t.Errorf("the deleted object's URL over a newer object's bytes answered %d, want %d", status, http.StatusPreconditionFailed)
	}

	expireURLKeyDebt(t, ctx, pool, debt, 2*urlKeySettleGrace)
	if err := urlKeyDrainer(pool, store.objects).Sweep(ctx); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if got := store.etag(t, ctx); got != newETag {
		t.Errorf("the key holds ETag %q after the drain, want the newer object's %q", got, newETag)
	}
	if got := purgeRowCount(t, ctx, pool, debt); got != 0 {
		t.Errorf("debt rows = %d, want 0: the newer object's write paid it", got)
	}
}

// A row of the same path bound to another bucket owns no bytes in the URL's:
// the drainer deletes what the deleted object's URL wrote there.
func TestPurgeDrainerDeletesTheURLKeyWhenTheNewerObjectIsInAnotherBucket(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)
	oldID := insertUpload(t, ctx, pool, f, time.Now().Add(urlKeyTTL))
	mustExec(t, ctx, pool, `DELETE FROM objects WHERE id = $1`, oldID)
	debt, _, ok := urlKeyDebt(t, ctx, pool, oldID)
	if !ok {
		t.Fatal("the delete left no debt for the key its URL can still write")
	}

	// The collection is rebound; the newer object is uploaded to the other
	// bucket.
	other := "bkt-" + uuid.New().String()[:8]
	mustExec(t, ctx, pool, `INSERT INTO buckets (backend_id, name, owner_tenant_id)
		 SELECT sb.id, $2, $3 FROM storage_backends sb WHERE sb.name = $1`, f.backend, other, f.tenantID)
	mustExec(t, ctx, pool, `UPDATE collections SET bucket_id = (SELECT id FROM buckets WHERE name = $2)
		 WHERE id = $1`, f.collectionID, other)
	newID := insertUpload(t, ctx, pool, f, time.Now().Add(urlKeyTTL))
	mustExec(t, ctx, pool, `UPDATE objects SET state = 'AVAILABLE', placement_bucket_id = upload_bucket_id WHERE id = $1`, newID)

	expireURLKeyDebt(t, ctx, pool, debt, 2*urlKeySettleGrace)
	deleter := &scriptedDeleter{}
	d := urlKeyDrainer(pool, deleter)

	// A storage migration's move holds the newer object's row while it copies
	// its bytes, perhaps into the URL's bucket, and records the placement
	// after: the drainer leaves the key until the move is done.
	move, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = move.Rollback(context.Background()) })
	if _, err := move.Exec(ctx, `SELECT 1 FROM objects WHERE id = $1 FOR KEY SHARE`, newID); err != nil {
		t.Fatalf("hold the row as a move does: %v", err)
	}
	if err := d.Sweep(ctx); err != nil {
		t.Fatalf("sweep during the move: %v", err)
	}
	if deleter.calls != 0 {
		t.Fatalf("storage deletes = %d while a move holds the newer object, want 0", deleter.calls)
	}
	if got := purgeRowCount(t, ctx, pool, debt); got != 1 {
		t.Fatalf("debt rows = %d while a move holds the newer object, want 1", got)
	}
	if err := move.Rollback(ctx); err != nil {
		t.Fatal(err)
	}

	mustExec(t, ctx, pool, `UPDATE pending_purges SET next_attempt_at = now() WHERE id = $1`, debt)
	if err := d.Sweep(ctx); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if deleter.calls != 1 {
		t.Errorf("storage deletes = %d, want 1: the newer object is in another bucket", deleter.calls)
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
			id := insertUpload(t, ctx, pool, f, expires)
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
