//go:build integration

package components

import (
	"context"
	"errors"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	"github.com/oleg-tkachuk/paladin/backend/internal/migstate"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
)

// An object deleted soon after its upload leaves a debt for the key its URL
// could still write (migration 139). That debt is owed to the bucket while
// Paladin holds the bucket; once an operator deletes the bucket, what is in
// it — and whatever a URL signed for it writes there later — is the
// operator's, so the debt goes with the bucket instead of holding it for up
// to limits.presign.max_ttl. A debt for bytes an object did own still holds
// it.

// unboundFixture is seedFixture with its collection gone, so that only purge
// debts can hold the bucket.
func unboundFixture(t *testing.T, ctx context.Context, pool *pgxpool.Pool, f fixture) {
	t.Helper()
	mustExec(t, ctx, pool, `DELETE FROM event_subscriptions WHERE tenant_id = $1`, f.tenantID)
	mustExec(t, ctx, pool, `DELETE FROM collections WHERE id = $1`, f.collectionID)
}

// pendingPurgeRefs is how many purge debts DeleteBucket counts on f's bucket.
func pendingPurgeRefs(t *testing.T, ctx context.Context, pool *pgxpool.Pool, f fixture) int64 {
	t.Helper()
	rows, err := sqlc.New(pool).CountBucketReferences(ctx, f.backend, f.bucket, migstate.HoldsBuckets(), true)
	if err != nil {
		t.Fatalf("count references: %v", err)
	}
	for _, r := range rows {
		if r.Relation == admindomain.RelationPendingPurges {
			return r.Count
		}
	}
	t.Fatalf("the count names no %s", admindomain.RelationPendingPurges)
	return 0
}

func bucketDebtCount(t *testing.T, ctx context.Context, pool *pgxpool.Pool, f fixture) int64 {
	t.Helper()
	var n int64
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pending_purges p JOIN buckets b ON b.id = p.bucket_id
		WHERE b.name = $1`, f.bucket).Scan(&n); err != nil {
		t.Fatalf("count debts: %v", err)
	}
	return n
}

// The stack test's cleanup: an object uploaded and deleted at once, then its
// bucket deleted. The delete used to be refused — "still referenced by 1
// objects awaiting purge" — until the URL expired. Both callers take the
// debts: the bucket reconciler, on a pool that bypasses row security, and
// the admin plane, as paladin_app scoped to the admin's own tenant, who sees
// no other tenant's debts.
func TestDeleteBucketTakesTheDebtsOfItsUploadURLs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		del  func(t *testing.T, pool *pgxpool.Pool, f fixture)
	}{
		{name: "the bucket reconciler", del: func(t *testing.T, pool *pgxpool.Pool, f fixture) {
			t.Helper()
			if err := adapters.NewBucketRepoV2(sqlc.New(pool), pool).Delete(ctx, f.backend, f.bucket, 0); err != nil {
				t.Fatalf("delete the bucket: %v", err)
			}
		}},
		{name: "the admin plane, for another tenant's bucket", del: func(t *testing.T, pool *pgxpool.Pool, f fixture) {
			t.Helper()
			admin := uuid.New()
			asRole(t, ctx, pool, appRole, &admin, func(tx pgx.Tx) {
				if err := adapters.NewBucketRepoV2(sqlc.New(pool), pool).DeleteTx(ctx, tx, f.backend, f.bucket, 0); err != nil {
					t.Fatalf("delete the bucket: %v", err)
				}
			})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pool := startPostgres(t)
			f := seedFixture(t, ctx, pool)
			id := insertUpload(t, ctx, pool, f, uuid.NewV7(), time.Now().Add(urlKeyTTL))
			mustExec(t, ctx, pool, `DELETE FROM objects WHERE id = $1`, id)
			if _, _, owes := urlKeyDebt(t, ctx, pool, id); !owes {
				t.Fatal("the delete left no debt for the key its URL can still write")
			}
			unboundFixture(t, ctx, pool, f)

			if got := pendingPurgeRefs(t, ctx, pool, f); got != 0 {
				t.Errorf("DeleteBucket counts %d debts holding the bucket, want 0: a URL's debt does not hold it", got)
			}
			tc.del(t, pool, f)
			if got := bucketDebtCount(t, ctx, pool, f); got != 0 {
				t.Errorf("%d debts left on the deleted bucket", got)
			}
		})
	}
}

// A debt for bytes an object owned still holds the bucket: Paladin owes their
// delete, which only the bucket's registration lets the drainer make.
func TestDeleteBucketIsStillHeldByAnObjectsPurgeDebt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)
	seedPurgeDebt(t, ctx, pool, f)
	id := insertUpload(t, ctx, pool, f, uuid.NewV7(), time.Now().Add(urlKeyTTL))
	mustExec(t, ctx, pool, `DELETE FROM objects WHERE id = $1`, id)
	unboundFixture(t, ctx, pool, f)

	if got := pendingPurgeRefs(t, ctx, pool, f); got != 1 {
		t.Errorf("DeleteBucket counts %d debts holding the bucket, want the object's 1", got)
	}
	err := adapters.NewBucketRepoV2(sqlc.New(pool), pool).Delete(ctx, f.backend, f.bucket, 0)
	if !errors.Is(err, admindomain.ErrConflict) {
		t.Fatalf("Delete = %v, want ErrConflict", err)
	}
	if got := bucketDebtCount(t, ctx, pool, f); got != 2 {
		t.Errorf("debts = %d after the refused delete, want both kept", got)
	}
}
