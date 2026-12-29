package adapters

import (
	"context"
	"crypto/sha256"
	"errors"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/oleg-tkachuk/paladin/backend/internal/middleware"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
)

// IdempotencyRepo backs the middleware.IdempotencyStore contract with
// the idempotency_keys and idempotency_reservations tables, both scoped per
// (tenant_id, method, principal, key). Expired rows of either are reclaimed
// by the worker's IdempotencyKeyPurger.
type IdempotencyRepo struct {
	q *sqlc.Queries
}

func NewIdempotencyRepo(q *sqlc.Queries) *IdempotencyRepo { return &IdempotencyRepo{q: q} }

var _ middleware.IdempotencyStore = (*IdempotencyRepo)(nil)

// Get returns (record, found=true) when a non-expired row exists. An expired
// one reports found=false: the middleware runs the RPC again and Put lands a
// fresh row beside it.
func (r *IdempotencyRepo) Get(ctx context.Context, k middleware.IdempotencyKey) (middleware.IdempotencyRecord, bool, error) {
	row, err := r.q.GetIdempotencyKey(ctx, pgUUID(k.TenantID), k.Method, k.Principal, k.Key)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return middleware.IdempotencyRecord{}, false, nil
		}
		return middleware.IdempotencyRecord{}, false, err
	}
	return middleware.IdempotencyRecord{Response: row.Response, RequestHash: row.RequestHash}, true, nil
}

// Reserve takes k for holder, over a reservation that has lapsed if there is
// one, and reports false when another call holds it.
func (r *IdempotencyRepo) Reserve(ctx context.Context, k middleware.IdempotencyKey, holder uuid.UUID, ttl time.Duration) (bool, error) {
	n, err := r.q.ReserveIdempotencyKey(ctx, pgUUID(k.TenantID), k.Method, k.Principal, k.Key, pgUUID(holder),
		pgtype.Interval{Microseconds: ttl.Microseconds(), Valid: true})
	return n == 1, err
}

// Release removes holder's reservation of k. One that another call took over
// is left alone.
func (r *IdempotencyRepo) Release(ctx context.Context, k middleware.IdempotencyKey, holder uuid.UUID) error {
	return r.q.ReleaseIdempotencyKey(ctx, pgUUID(k.TenantID), k.Method, k.Principal, k.Key, pgUUID(holder))
}

// Put memoises a serialised response and releases holder's reservation in one
// statement.
// Note: callers must NOT pass an empty key — the middleware
// upstream guards that, but the DB has no CHECK constraint so a stray
// empty would silently coalesce per-principal. Audit the call site if
// you add a second caller in the future.
func (r *IdempotencyRepo) Put(ctx context.Context, k middleware.IdempotencyKey, holder uuid.UUID, rec middleware.IdempotencyRecord, expiresAt time.Time) error {
	sum := sha256.Sum256(rec.Response)
	return r.q.PutIdempotencyKey(ctx, pgUUID(k.TenantID), k.Method, k.Principal, k.Key, pgUUID(holder),
		rec.Response, sum[:], rec.RequestHash, pgTS(expiresAt))
}
