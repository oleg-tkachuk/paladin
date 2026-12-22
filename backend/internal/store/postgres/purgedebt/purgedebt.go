// Package purgedebt records what a purge owes a storage migration in flight.
//
// A purge deletes an object's row, or one version's, and records its bytes
// as a debt in pending_purges, for the bucket they are in: the object's key
// and each of its versions' (ADR-0054). While the tenant
// migrates (ADR-0051) the bytes may also be in the migration's other bucket:
// a move leaves the source's copy until cleanup, and a rollback's move the
// target's. Neither the cleanup nor a later attempt will find them again —
// both walk object rows, and the row is gone — so the purge itself records
// them, on the transaction that deletes the row: for each debt that
// transaction recorded, one per other bucket, which the purge drainer
// deletes and retries like any other. Recorded with the
// delete, they survive a crash at any step after it, and a delete of bytes
// already gone succeeds.
//
// Every purge path calls it: the lifecycle hard delete, a permanent delete
// and the delete of one version. It runs after the row's DELETE on the same transaction: a move
// holds the row while it copies (FOR KEY SHARE), so a purge either waits for
// the move and then owes the copy it made, or ran first and leaves nothing to
// move.
package purgedebt

import (
	"context"
	"fmt"
	"uuid"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/oleg-tkachuk/paladin/backend/internal/migstate"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
)

// Purge is one purge: whose object's rows it deleted. Its own debts, already
// recorded on the transaction, say where each key's bytes were; a key is the
// same in either bucket of the migration (ADR-0052).
type Purge struct {
	TenantID uuid.UUID
	ObjectID uuid.UUID
}

// RecordMigrationCopies records, for each debt p recorded on q's
// transaction, the copy a storage migration in flight may have left in its
// other bucket. It returns how many debts it recorded: none when the tenant
// is not migrating.
func RecordMigrationCopies(ctx context.Context, q *sqlc.Queries, p Purge) (int64, error) {
	n, err := q.InsertMigrationPurgeDebts(ctx, pgtype.UUID{Bytes: p.TenantID, Valid: true},
		pgtype.UUID{Bytes: p.ObjectID, Valid: true}, migstate.Owing())
	if err != nil {
		return 0, fmt.Errorf("record the migration's copies as purge debt: %w", err)
	}
	return n, nil
}
