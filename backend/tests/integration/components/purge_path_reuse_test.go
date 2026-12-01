//go:build integration

package components

import (
	"context"
	"errors"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/objecth"
	"github.com/oleg-tkachuk/paladin/backend/internal/storage/storagepath"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/objectpath"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
)

// orphanPath is the path seedPurgeDebt owes bytes at.
const orphanPath = "k-orphan"

// insertWaitBudget is how long an insert may wait on a held path lock before
// the test concludes it is blocked.
const insertWaitBudget = 300 * time.Millisecond

// A storage key was once derived from the path, so an object uploaded where
// a permanently deleted one lived wrote the same key, and the drainer had to
// referee whose bytes were there. A row's key is its own now (ADR-0052): the
// drainer deletes the debt's key at once, whatever object holds the path,
// and never the newer object's.
func TestPurgeDrainerDeletesADebtsKeyWhateverObjectHoldsItsPath(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)
	debt := seedPurgeDebt(t, ctx, pool, f)

	repo := adapters.NewObjectRepo(sqlc.New(pool), pool)
	newerID := uuid.NewV7()
	newerPath, err := storagepath.RowPath(f.tenantID, newerID, orphanPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CreateObject(ctx, objecth.CreateObjectArgs{ObjectID: newerID,
		TenantID: f.tenantID, Collection: f.collection, Key: orphanPath, Path: newerPath,
		PresignExpiresAt: time.Now().Add(time.Hour), UploadBackendID: f.backend, UploadBucket: f.bucket,
	}); err != nil {
		t.Fatalf("upload at the reused path: %v", err)
	}

	deleter := &scriptedDeleter{}
	d := &worker.PurgeDrainer{
		Pool: pool, Q: sqlc.New(pool), Storage: deleter,
		BatchSize: 10, MaxBackoff: time.Hour, Logger: zap.NewNop(),
	}
	if err := d.Sweep(ctx); err != nil {
		t.Fatalf("Sweep = %v, want nil", err)
	}
	if want := pathOf(f.tenantID, f.collection, orphanPath); len(deleter.paths) != 1 || deleter.paths[0] != want {
		t.Fatalf("deleted %v, want only the debt's key %s", deleter.paths, want)
	}
	if got := purgeRowCount(t, ctx, pool, debt); got != 0 {
		t.Errorf("debt rows = %d, want 0", got)
	}
}

// An object insert waits while a purge holds its path's lock, and proceeds
// once the purge's transaction ends — so no upload starts between a purge's
// decision and its storage delete.
func TestObjectInsertWaitsForAPurgeOfItsPath(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)
	repo := adapters.NewObjectRepo(sqlc.New(pool), pool)
	args := objecth.CreateObjectArgs{ObjectID: uuid.NewV7(),
		TenantID: f.tenantID, Collection: f.collection, Key: orphanPath, Path: pathOf(f.tenantID, f.collection, orphanPath),
		PresignExpiresAt: time.Now().Add(time.Hour), UploadBackendID: f.backend, UploadBucket: f.bucket,
	}

	purge := holdPathForPurge(t, ctx, pool, f)
	waitCtx, cancel := context.WithTimeout(ctx, insertWaitBudget)
	defer cancel()
	if _, err := repo.CreateObject(waitCtx, args); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("an insert during a purge of its path returned %v, want it to wait", err)
	}

	if err := purge.Commit(ctx); err != nil {
		t.Fatalf("end the purge: %v", err)
	}
	if _, err := repo.CreateObject(ctx, args); err != nil {
		t.Fatalf("insert after the purge: %v", err)
	}
}

// holdPathForPurge opens a transaction that has decided to purge orphanPath
// and still holds its lock.
func holdPathForPurge(t *testing.T, ctx context.Context, pool *pgxpool.Pool, f fixture) interface {
	Commit(context.Context) error
} {
	t.Helper()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	verdict, err := objectpath.Check(ctx, sqlc.New(pool).WithTx(tx), f.tenantID, f.collection, orphanPath)
	if err != nil || verdict != objectpath.Delete {
		t.Fatalf("check an unused path = %v, %v; want Delete", verdict, err)
	}
	return tx
}
