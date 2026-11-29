// Package objectpath keeps a byte purge off a storage key that a new object
// has taken.
//
// An object's bytes live at a key derived from tenant, collection name and
// path — not from the object's id. A permanent delete removes the row first
// and owes the bytes to pending_purges; once the row is gone the path is free,
// and a new object uploaded there writes the same key. Deleting "the old
// bytes" after that deletes the new object's.
//
// Two rules close it. Every object row is inserted under Lock, and every
// purge decides under Check, on the transaction that then issues the storage
// delete. A row is always inserted before its bytes are written, so a purge
// that finds no row while holding the lock deletes bytes nobody owns, and an
// upload that starts after it writes after the delete.
package objectpath

import (
	"context"
	"errors"
	"hash/fnv"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/oleg-tkachuk/paladin/backend/internal/storage/storagepath"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
)

// keySeparator joins the key's parts. Postgres text cannot hold NUL, so no
// part contains it and two different paths never join to the same string.
const keySeparator = "\x00"

// lockKey is the advisory-lock key for one storage path. The collection is
// named, not identified: a collection deleted and created again has a new id
// but the same storage prefix.
func lockKey(tenantID uuid.UUID, collection, path string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(tenantID.String() + keySeparator + collection + keySeparator + path))
	// A lock key: wrapping into the signed range is intended.
	return int64(h.Sum64()) // #nosec G115 -- a hash reinterpreted as a lock key; every bit pattern is a valid key
}

// Lock waits for the path's lock on q's transaction. Object inserts take it,
// so none lands while a purge of the same path is deciding.
func Lock(ctx context.Context, q *sqlc.Queries, tenantID uuid.UUID, collection, path string) error {
	return q.LockObjectPath(ctx, lockKey(tenantID, collection, path))
}

// Verdict is what a purge may do with the bytes at a path.
type Verdict int

const (
	// Delete: no row owns the path; the bytes are the purge's to delete.
	Delete Verdict = iota
	// Superseded: an object whose bytes were written owns the path. Its write
	// replaced the bytes the purge was for, so the debt is paid without a
	// delete — which would remove that object's bytes.
	Superseded
	// Defer: an upload may be writing the path, or another transaction holds
	// its lock. Leave the debt for a later attempt.
	Defer
	// Unaddressable: the key predates the key contract and composes to no
	// path of its own (storagepath.Compose refuses it). The bytes it was
	// written at may be a canonical object's, so the debt is settled without
	// a delete; retrying could never succeed.
	Unaddressable
)

// Check decides a purge of the bytes at a path. It must run on the
// transaction that then issues the storage delete: the lock it takes is held
// until that transaction ends. It never waits, so a purge cannot stall behind
// an upload or deadlock with another purge.
func Check(ctx context.Context, q *sqlc.Queries, tenantID uuid.UUID, collection, path string) (Verdict, error) {
	if v, locked, err := lockPath(ctx, q, tenantID, collection, path); !locked {
		return v, err
	}
	state, err := q.ObjectStateAtPath(ctx, pgtype.UUID{Bytes: tenantID, Valid: true}, collection, path)
	if errors.Is(err, pgx.ErrNoRows) {
		return Delete, nil
	}
	if err != nil {
		return Defer, err
	}
	return ownedBy(state), nil
}

// CheckIn is Check for the bytes at a path in one bucket: only a row whose
// bytes are placed in bucketID, or whose upload URL may still write there,
// owns them. A row of the same path in another bucket — its collection
// rebound since — owns none of them, so the purge deletes them.
//
// That row is locked first (FOR UPDATE, never waiting): a storage migration's
// move holds it while it copies its bytes into another bucket, this one
// perhaps, and records the placement only after. A row held so is a Defer,
// and a move cannot start on a row the purge holds.
//
// The purge of the key a deleted row's upload URL could write decides by it:
// that debt names the URL's bucket, which need not be where a later row of
// the path is.
func CheckIn(ctx context.Context, q *sqlc.Queries, tenantID uuid.UUID, collection, path string, bucketID pgtype.UUID) (Verdict, error) {
	if v, locked, err := lockPath(ctx, q, tenantID, collection, path); !locked {
		return v, err
	}
	tenant := pgtype.UUID{Bytes: tenantID, Valid: true}
	row, err := q.LockObjectAtPathForBucket(ctx, tenant, collection, path, bucketID)
	if errors.Is(err, pgx.ErrNoRows) {
		// No row, or one another transaction holds: only a read tells which.
		_, err = q.ObjectStateAtPath(ctx, tenant, collection, path)
		if errors.Is(err, pgx.ErrNoRows) {
			return Delete, nil
		}
		return Defer, err
	}
	if err != nil {
		return Defer, err
	}
	if !row.InBucket {
		return Delete, nil
	}
	return ownedBy(row.State), nil
}

// lockPath takes the path's lock for a purge. It reports whether it holds it;
// when it does not, the verdict and error are the purge's.
func lockPath(ctx context.Context, q *sqlc.Queries, tenantID uuid.UUID, collection, path string) (Verdict, bool, error) {
	if _, err := storagepath.Compose(tenantID, collection, path); err != nil {
		return Unaddressable, false, nil
	}
	locked, err := q.TryLockObjectPath(ctx, lockKey(tenantID, collection, path))
	if err != nil || !locked {
		return Defer, false, err
	}
	return Delete, true, nil
}

// ownedBy is the verdict on bytes a row in state owns.
func ownedBy(state sqlc.ObjectState) Verdict {
	switch state {
	case sqlc.ObjectStateAVAILABLE, sqlc.ObjectStateDELETED:
		// Promoted only once its bytes were confirmed, so they were written.
		return Superseded
	default:
		return Defer
	}
}
