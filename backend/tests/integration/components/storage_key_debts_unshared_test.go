//go:build integration

package components

import (
	"context"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/bucketgate"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/multiparth"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	"github.com/oleg-tkachuk/paladin/backend/internal/storage/storagepath"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
)

// sharedDebts counts the purge and multipart abort debts that name a key a
// live object holds: the debts the purge would delete a live object's bytes
// for, now that nothing referees them (ADR-0052, stage 4).
func sharedDebts(t *testing.T, ctx context.Context, pool *pgxpool.Pool) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(ctx, `
		SELECT (SELECT count(*) FROM pending_purges p JOIN objects o ON o.storage_key = p.storage_key)
		     + (SELECT count(*) FROM pending_multipart_aborts a JOIN objects o ON o.storage_key = a.storage_key)`,
	).Scan(&n); err != nil {
		t.Fatalf("count shared debts: %v", err)
	}
	return n
}

// rowPathOf is the path a new row id takes for key, as objecth.NewObjectPath
// chooses it.
func rowPathOf(t *testing.T, tenantID, id uuid.UUID, key string) storagepath.Path {
	t.Helper()
	p, err := storagepath.RowPath(tenantID, id, key)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// Every writer of a debt names the deleted row's own key, so an object created
// at the same path afterwards holds none of them: a permanent delete's debt
// and its upload-URL debt, and a multipart session's abort debt.
func TestNoDebtNamesAKeyALiveObjectHolds(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)
	objects := adapters.NewObjectRepo(sqlc.New(pool), pool)
	multipart := adapters.NewMultipartRepo(sqlc.New(pool), pool)
	// One path reused by single-shot uploads, another by multipart ones: a
	// path holds one live object at a time.
	const key, multipartKey = "reused/report.pdf", "reused/archive.bin"

	create := func() uuid.UUID {
		t.Helper()
		id := uuid.NewV7()
		if _, err := objects.CreateObject(ctx, objecth.CreateObjectArgs{ObjectID: id,
			TenantID: f.tenantID, Collection: f.collection, Key: key, Path: rowPathOf(t, f.tenantID, id, key),
			PresignExpiresAt: time.Now().Add(time.Hour), UploadBackendID: f.backend, UploadBucket: f.bucket,
		}); err != nil {
			t.Fatalf("create at %s: %v", key, err)
		}
		return id
	}
	initiate := func() uuid.UUID {
		t.Helper()
		meta, err := multipart.LookupBucketMeta(ctx, f.tenantID, f.collection, bucketgate.BytesWrite)
		if err != nil {
			t.Fatal(err)
		}
		id := uuid.NewV7()
		if _, err := multipart.InitiateSession(ctx, multiparth.InitiateArgs{
			TenantID: f.tenantID, Collection: f.collection, Key: multipartKey, Path: rowPathOf(t, f.tenantID, id, multipartKey),
			ContentType: "application/octet-stream", TotalParts: 2, PartSizeBytes: 5 << 20, SizeHint: 5<<20 + 1,
			ChecksumAlgo: "SHA256",
		}, id, "upload-"+uuid.New().String()[:8], meta.BackendID, meta.BucketName); err != nil {
			t.Fatalf("initiate at %s: %v", multipartKey, err)
		}
		return id
	}

	// A permanent delete of an anchored row: its own debt and the one for
	// the key its upload URL may still write.
	deleted := create()
	if err := objects.RunInTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return objects.HardDeleteTx(ctx, tx, f.tenantID, deleted, 0)
	}); err != nil {
		t.Fatalf("permanent delete: %v", err)
	}
	// A multipart upload whose object goes: its session's abort debt.
	abandoned := initiate()
	mustExec(t, ctx, pool, `DELETE FROM objects WHERE id = $1`, abandoned)

	var purges, aborts int
	if err := pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM pending_purges WHERE object_id = ANY($1)),
		(SELECT count(*) FROM pending_multipart_aborts WHERE object_id = $2)`,
		[]uuid.UUID{deleted, abandoned}, abandoned).Scan(&purges, &aborts); err != nil {
		t.Fatal(err)
	}
	if purges == 0 || aborts == 0 {
		t.Fatalf("debts written: %d purge, %d abort; want both kinds", purges, aborts)
	}

	create()
	initiate()
	if n := sharedDebts(t, ctx, pool); n != 0 {
		t.Errorf("%d debts name a key a live object at the same path holds, want 0", n)
	}
}
