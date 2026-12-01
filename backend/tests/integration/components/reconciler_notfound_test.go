//go:build integration

package components

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
	"github.com/oleg-tkachuk/paladin/backend/internal/storage/s3adapter"
	"github.com/oleg-tkachuk/paladin/backend/internal/storage/storagepath"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
	"github.com/oleg-tkachuk/paladin/backend/tests/objectrow"
)

// These drive the real ReconcilerV2 loop — real Transitioner, real
// ReconcilerProbe, real SQL — with only the S3 HEAD faked, because the HEAD
// result is the input whose classification was broken.
//
// The bug this covers: reconciler_probe's isNotFoundErr was a `return false`
// stub, so HeadByObjectID returned every HEAD failure as an error, reconcile()
// took its `if err != nil` branch, and MarkFailed was unreachable for exactly
// the objects it was written for. In production that showed up as 29
// pending-expired objects surviving indefinitely and 174 "failed to HEAD
// object" warnings in four minutes.

// headFunc adapts a function to adapters.HeadProber.
type headFunc func(ctx context.Context, backendID, bucket string, path storagepath.Path) (string, int64, string, string, error)

func (f headFunc) Head(ctx context.Context, backendID string, bucket string, path storagepath.Path, _ string) (string, int64, string, string, error) {
	return f(ctx, backendID, bucket, path)
}

// DeleteObject is never reached here: these objects are absent, not
// mismatched.
func (headFunc) DeleteObject(context.Context, string, string, storagepath.Path) error {
	return nil
}

// tickDeadline bounds one reconciler tick. Generous on purpose: the full
// components suite runs in parallel, each test on its own cloned database, and
// a tick there can take seconds. A tick that still overruns it fails the test
// instead of leaving the object half-reconciled.
const tickDeadline = time.Minute

// runOneTick runs exactly one reconciler tick to completion, synchronously:
// ScanPendingExpired → reconcile → transition, the path Run schedules. A tick
// failure is expected in the unreachable-backend cases, so it is only logged;
// the test asserts on the state the tick left behind.
func runOneTick(t *testing.T, probe worker.StorageProbe, sm *statemachine.Transitioner) {
	t.Helper()
	r := worker.NewReconcilerV2(sm, probe, worker.ReconcilerV2Config{
		// The seeded objects lapsed 48h ago, so any small grace picks them
		// up. Not sub-second, though: ScanPendingExpired passes
		// graceBeyond.String() straight into a Postgres interval cast, and
		// Go renders sub-microsecond durations as "1ns", which Postgres
		// rejects — the scan then errors and the tick returns that instead.
		PendingGraceTTL: time.Second,
		BatchSize:       100,
	}, zap.NewNop())

	ctx, cancel := context.WithTimeout(context.Background(), tickDeadline)
	defer cancel()
	err := r.RunOnce(ctx)
	if ctx.Err() != nil {
		t.Fatalf("reconciler tick did not finish within %v: %v", tickDeadline, err)
	}
	if err != nil {
		t.Logf("reconciler tick reported: %v", err)
	}
}

// TestReconcilerDiscardsWhenBytesAreAbsent is the regression test: a HEAD
// that says "no such object" must reach DiscardFailed, not the error branch.
// The object is deleted rather than kept as FAILED, and its key is free again.
func TestReconcilerDiscardsWhenBytesAreAbsent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)

	id := uuid.NewV7()
	mustExec(t, ctx, pool, `
		INSERT INTO objects (id, tenant_id, collection_id, upload_bucket_id, path, state,
		                     content_type, checksum_algorithm, presign_expires_at, storage_key)
		SELECT $1, $2, c.id, c.bucket_id, 'k-gone', 'PENDING', 'application/octet-stream', 0,
		       now() - interval '48 hours', `+objectrow.EarlierKey("$2", "c.name", "'k-gone'")+`
		  FROM collections c WHERE c.tenant_id = $2 AND c.name = $3`,
		id, f.tenantID, f.collection)

	// The backend answers exactly as garage/seaweedfs did in production: the
	// object is not there. Built through the real s3adapter wrapper so the
	// test depends on the sentinel contract, not on a hand-made error.
	probe := adapters.NewReconcilerProbe(sqlc.New(pool),
		headFunc(func(context.Context, string, string, storagepath.Path) (string, int64, string, string, error) {
			return "", 0, "", "", fmt.Errorf("head: %w: %w", s3adapter.ErrObjectNotFound,
				errors.New("operation error S3: HeadObject, https response error StatusCode: 404, NotFound"))
		}))

	runOneTick(t, probe, statemachine.New(pool))

	if !objectGone(t, ctx, pool, id) {
		t.Errorf("the object is still there — DiscardFailed was not reached")
	}
	// The key is free: a retry at the same path is not refused.
	mustExec(t, ctx, pool, `
		INSERT INTO objects (id, tenant_id, collection_id, upload_bucket_id, path, state,
		                     content_type, checksum_algorithm, storage_key)
		SELECT $1, $2, c.id, c.bucket_id, 'k-gone', 'PENDING', 'application/octet-stream', 0, `+objectrow.EarlierKey("$2", "c.name", "'k-gone'")+`
		  FROM collections c WHERE c.tenant_id = $2 AND c.name = $3`, uuid.NewV7(), f.tenantID, f.collection)
}

// TestReconcilerLeavesPendingWhenBackendIsUnreachable is the safety half, and
// the more important of the two. A backend that cannot answer must leave the
// object PENDING for the next tick: discarding is terminal, and discarding a
// live object deletes it.
func TestReconcilerLeavesPendingWhenBackendIsUnreachable(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)

	id := uuid.NewV7()
	mustExec(t, ctx, pool, `
		INSERT INTO objects (id, tenant_id, collection_id, upload_bucket_id, path, state,
		                     content_type, checksum_algorithm, presign_expires_at, storage_key)
		SELECT $1, $2, c.id, c.bucket_id, 'k-unreachable', 'PENDING', 'application/octet-stream', 0,
		       now() - interval '48 hours', `+objectrow.EarlierKey("$2", "c.name", "'k-unreachable'")+`
		  FROM collections c WHERE c.tenant_id = $2 AND c.name = $3`,
		id, f.tenantID, f.collection)

	probe := adapters.NewReconcilerProbe(sqlc.New(pool),
		headFunc(func(context.Context, string, string, storagepath.Path) (string, int64, string, string, error) {
			// No sentinel: the backend is down, not empty.
			return "", 0, "", "", errors.New("head: dial tcp: connection refused")
		}))

	runOneTick(t, probe, statemachine.New(pool))

	if got := objectState(t, ctx, pool, id); got != "PENDING" {
		t.Errorf("object state = %s, want PENDING — an unreachable backend must "+
			"never produce a terminal transition", got)
	}
}

// TestReconcilerPromotesWhenBytesArePresent pins the other branch, so a future
// change to the classification cannot quietly turn a successful HEAD into a
// FAILED. This is the path that already worked in production (2 of 31 objects
// promoted after the pool fix landed).
func TestReconcilerPromotesWhenBytesArePresent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)

	id := uuid.NewV7()
	mustExec(t, ctx, pool, `
		INSERT INTO objects (id, tenant_id, collection_id, upload_bucket_id, path, state,
		                     content_type, checksum_algorithm, presign_expires_at, storage_key)
		SELECT $1, $2, c.id, c.bucket_id, 'k-present', 'PENDING', 'application/octet-stream', 0,
		       now() - interval '48 hours', `+objectrow.EarlierKey("$2", "c.name", "'k-present'")+`
		  FROM collections c WHERE c.tenant_id = $2 AND c.name = $3`,
		id, f.tenantID, f.collection)

	probe := adapters.NewReconcilerProbe(sqlc.New(pool),
		headFunc(func(context.Context, string, string, storagepath.Path) (string, int64, string, string, error) {
			return "etag-1", 4096, "", "", nil
		}))

	runOneTick(t, probe, statemachine.New(pool))

	if got := objectState(t, ctx, pool, id); got != "AVAILABLE" {
		t.Errorf("object state = %s, want AVAILABLE", got)
	}
}

// TestPendingOverdueCountsWhatTheReconcilerCannotSettle covers the signal
// behind PaladinUploadsNotSettling: with the backend unreachable the tick
// leaves the overdue object PENDING — and succeeds — so only PendingOverdue
// shows it. An object not yet due, and one already settled, are not counted.
func TestPendingOverdueCountsWhatTheReconcilerCannotSettle(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)

	// Every row keeps its anchor: the promoted one's URL is yet to settle.
	seed := func(path, state string, expiresIn time.Duration) {
		expires := time.Now().Add(expiresIn)
		seedObject(t, ctx, pool, objectrow.Row{
			TenantID: f.tenantID, Collection: f.collection, Path: path, State: state,
			PresignExpiresAt: &expires, Unsettled: true,
		})
	}
	const overdue, notDue = -48 * time.Hour, time.Hour
	seed("k-overdue", objectrow.StatePending, overdue)
	seed("k-not-due", objectrow.StatePending, notDue)
	seed("k-settled", objectrow.StateAvailable, overdue)

	probe := adapters.NewReconcilerProbe(sqlc.New(pool),
		headFunc(func(context.Context, string, string, storagepath.Path) (string, int64, string, string, error) {
			return "", 0, "", "", errors.New("head: dial tcp: connection refused")
		}))
	sm := statemachine.New(pool)
	runOneTick(t, probe, sm)

	count, oldest, err := sm.PendingOverdue(ctx, time.Second)
	if err != nil {
		t.Fatalf("PendingOverdue: %v", err)
	}
	if count != 1 {
		t.Errorf("count = %d, want 1: only the overdue PENDING object", count)
	}
	if want := 48 * time.Hour; oldest < want-time.Minute || oldest > want {
		t.Errorf("oldest = %v, want just under %v", oldest, want)
	}
}

// objectGone reports whether the object row no longer exists — what a failed
// object leaves behind since DiscardFailed deletes it.
func objectGone(t *testing.T, ctx context.Context, pool *pgxpool.Pool, id uuid.UUID) bool {
	t.Helper()
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM objects WHERE id = $1`, id).Scan(&n); err != nil {
		t.Fatalf("count object: %v", err)
	}
	return n == 0
}
