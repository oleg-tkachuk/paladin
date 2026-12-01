//go:build integration

package components

import (
	"context"
	"errors"
	"sync"
	"testing"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/tests/objectrow"

	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
	"github.com/oleg-tkachuk/paladin/backend/internal/storage/storagepath"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
)

// mismatchProber reports a stored object of a size the test chooses and
// records deletes.
type mismatchProber struct {
	size      int64
	checksum  string
	deleteErr error

	mu      sync.Mutex
	deleted []string
	algos   []string
}

func (p *mismatchProber) Head(_ context.Context, _ string, _ string, path storagepath.Path, algo string) (string, int64, string, string, error) {
	p.mu.Lock()
	p.algos = append(p.algos, algo)
	p.mu.Unlock()
	return "etag", p.size, p.checksum, "", nil
}

func (p *mismatchProber) DeleteObject(_ context.Context, _ string, _ string, path storagepath.Path) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.deleted = append(p.deleted, path.String())
	return p.deleteErr
}

// The reconciler promoted whatever a HEAD reported. An object registered at
// 10 bytes whose stored bytes are 11 — a backend that did not enforce the
// signed Content-Length — was made AVAILABLE at the wrong size. It now
// deletes those bytes and fails the row.
func TestReconcilerDiscardsBytesThatBreakTheRegistration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)

	id := uuid.NewV7()
	mustExec(t, ctx, pool, `
		INSERT INTO objects (id, tenant_id, collection_id, upload_bucket_id, path, state, content_type,
		                     size_bytes, checksum_algorithm, checksum, presign_expires_at, storage_key)
		SELECT $1, $2, c.id, c.bucket_id, 'k-wrong', 'PENDING', 'text/plain', 10, 2,
		       '47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU=', now() - interval '48 hours', `+objectrow.EarlierKey("$2", "c.name", "'k-wrong'")+`
		  FROM collections c WHERE c.tenant_id = $2 AND c.name = $3`,
		id, f.tenantID, f.collection)

	prober := &mismatchProber{size: 11}
	runOneTick(t, adapters.NewReconcilerProbe(sqlc.New(pool), prober), statemachine.New(pool))

	if !objectGone(t, ctx, pool, id) {
		t.Fatal("the mismatched object is still there, want it discarded")
	}
	prober.mu.Lock()
	defer prober.mu.Unlock()
	if len(prober.deleted) == 0 || prober.deleted[0] != pathOf(f.tenantID, f.collection, "k-wrong").String() {
		t.Fatalf("deleted %v, want the mismatched bytes", prober.deleted)
	}
	// HEAD was asked for the object's own algorithm.
	if len(prober.algos) == 0 || prober.algos[0] != "SHA256" {
		t.Fatalf("HEAD asked for %v, want SHA256", prober.algos)
	}
}

// A checksum the store reports that differs from the registered one is the
// same breach.
func TestReconcilerDiscardsAChecksumMismatch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)

	id := uuid.NewV7()
	mustExec(t, ctx, pool, `
		INSERT INTO objects (id, tenant_id, collection_id, upload_bucket_id, path, state, content_type,
		                     size_bytes, checksum_algorithm, checksum, presign_expires_at, storage_key)
		SELECT $1, $2, c.id, c.bucket_id, 'k-sum', 'PENDING', 'text/plain', 10, 2,
		       '47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU=', now() - interval '48 hours', `+objectrow.EarlierKey("$2", "c.name", "'k-sum'")+`
		  FROM collections c WHERE c.tenant_id = $2 AND c.name = $3`,
		id, f.tenantID, f.collection)

	prober := &mismatchProber{size: 10, checksum: "ZIdsV7fkVDpbmwOztBQpJTYMtaHSYOPwqP2wlOYsrdU="}
	runOneTick(t, adapters.NewReconcilerProbe(sqlc.New(pool), prober), statemachine.New(pool))

	if !objectGone(t, ctx, pool, id) {
		t.Fatal("the mismatched object is still there, want it discarded")
	}
}

// When the bytes cannot be deleted the row stays PENDING: a discarded row is
// never revisited, so discarding it would leave the bytes stored for good.
func TestReconcilerKeepsAMismatchPendingWhileItsBytesRemain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)

	id := uuid.NewV7()
	mustExec(t, ctx, pool, `
		INSERT INTO objects (id, tenant_id, collection_id, upload_bucket_id, path, state, content_type,
		                     size_bytes, checksum_algorithm, presign_expires_at, storage_key)
		SELECT $1, $2, c.id, c.bucket_id, 'k-stuck', 'PENDING', 'text/plain', 10, 2, now() - interval '48 hours', `+objectrow.EarlierKey("$2", "c.name", "'k-stuck'")+`
		  FROM collections c WHERE c.tenant_id = $2 AND c.name = $3`,
		id, f.tenantID, f.collection)

	prober := &mismatchProber{size: 99, deleteErr: errors.New("s3 down")}
	runOneTick(t, adapters.NewReconcilerProbe(sqlc.New(pool), prober), statemachine.New(pool))

	if got := objectState(t, ctx, pool, id); got != "PENDING" {
		t.Fatalf("state = %s, want PENDING while the bytes remain", got)
	}
}

// A matching object is promoted as before, with the registered checksum kept
// when the store reports none.
func TestReconcilerPromotesBytesThatMatchTheRegistration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)

	id := uuid.NewV7()
	mustExec(t, ctx, pool, `
		INSERT INTO objects (id, tenant_id, collection_id, upload_bucket_id, path, state, content_type,
		                     size_bytes, checksum_algorithm, checksum, presign_expires_at, storage_key)
		SELECT $1, $2, c.id, c.bucket_id, 'k-right', 'PENDING', 'text/plain', 10, 2,
		       '47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU=', now() - interval '48 hours', `+objectrow.EarlierKey("$2", "c.name", "'k-right'")+`
		  FROM collections c WHERE c.tenant_id = $2 AND c.name = $3`,
		id, f.tenantID, f.collection)

	prober := &mismatchProber{size: 10}
	runOneTick(t, adapters.NewReconcilerProbe(sqlc.New(pool), prober), statemachine.New(pool))

	if got := objectState(t, ctx, pool, id); got != "AVAILABLE" {
		t.Fatalf("state = %s, want AVAILABLE", got)
	}
	var sum string
	if err := pool.QueryRow(ctx, `SELECT checksum FROM objects WHERE id = $1`, id).Scan(&sum); err != nil {
		t.Fatal(err)
	}
	if sum != "47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU=" {
		t.Fatalf("checksum = %q, want the registered one kept", sum)
	}
	prober.mu.Lock()
	defer prober.mu.Unlock()
	if len(prober.deleted) != 0 {
		t.Fatalf("deleted %v from a matching object", prober.deleted)
	}
}
