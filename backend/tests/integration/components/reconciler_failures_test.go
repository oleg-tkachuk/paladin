//go:build integration

package components

import (
	"context"
	"testing"
	"time"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/tests/objectrow"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
)

// When a transition the reconciler attempts fails, the tick still succeeds and
// the object stays PENDING for the next one, so a log line is all an operator
// gets. These tests make the database fail mid-tick — the probe closes the
// test's own pool — and pin that each failure says so.

// closingProbe answers HEAD with found and size, closing pool on HEAD or, when
// closeOnDelete is set, ending the reconciler's transaction on the delete of
// mismatched bytes: that delete runs on the row's lock, whose connection a
// pool.Close would wait on.
type closingProbe struct {
	pool          *pgxpool.Pool
	found         bool
	size          int64
	closeOnDelete bool
}

func (p closingProbe) HeadByObjectID(context.Context, uuid.UUID) (string, int64, string, string, statemachine.Placement, bool, error) {
	if !p.closeOnDelete {
		p.pool.Close()
	}
	return "etag", p.size, "", "", statemachine.Placement{}, p.found, nil
}

func (p closingProbe) DeleteByObjectID(ctx context.Context, _ uuid.UUID) error {
	if p.closeOnDelete {
		if _, err := p.pool.Exec(ctx, terminateLockHolderSQL); err != nil {
			return err
		}
	}
	return nil
}

// terminateLockHolderSQL ends every other session of this database that sits
// in an open transaction: the reconciler's, holding the row it discards.
const terminateLockHolderSQL = `SELECT pg_terminate_backend(pid) FROM pg_stat_activity
	 WHERE datname = current_database() AND pid <> pg_backend_pid() AND state = 'idle in transaction'`

// seedOverdue inserts a PENDING object registered at size bytes whose upload
// window lapsed long ago.
func seedOverdue(t *testing.T, ctx context.Context, pool *pgxpool.Pool, size int64) {
	t.Helper()
	f := seedFixture(t, ctx, pool)
	mustExec(t, ctx, pool, `
		INSERT INTO objects (id, tenant_id, collection_id, upload_bucket_id, path, state, content_type,
		                     size_bytes, checksum_algorithm, presign_expires_at, storage_key)
		SELECT $1, $2, c.id, c.bucket_id, 'k-overdue', 'PENDING', 'application/octet-stream', $4, 0,
		       now() - interval '48 hours', `+objectrow.EarlierKey("$2", "c.name", "'k-overdue'")+`
		  FROM collections c WHERE c.tenant_id = $2 AND c.name = $3`, uuid.NewV7(), f.tenantID, f.collection, size)
}

// reconcileLogged runs the reconciler for a few ticks and returns its log.
func reconcileLogged(t *testing.T, pool *pgxpool.Pool, probe worker.StorageProbe) *observer.ObservedLogs {
	t.Helper()
	core, logs := observer.New(zap.WarnLevel)
	r := worker.NewReconcilerV2(statemachine.New(pool), probe, worker.ReconcilerV2Config{
		PendingGraceTTL: time.Second,
	}, zap.New(core))
	// One whole tick, run to its end. Run with a fixed sleep before cancelling
	// raced the first tick under load: a context cancelled mid-tick cut the
	// scan short and the line a test waits for was never logged. The tick's
	// own error is not the test's business; the tests read what it logged.
	ctx, cancel := context.WithTimeout(context.Background(), reconcileTickTimeout)
	defer cancel()
	_ = r.RunOnce(ctx)
	return logs
}

// reconcileTickTimeout bounds one reconciler tick in these tests: a hang
// fails the test rather than the suite's deadline.
const reconcileTickTimeout = 30 * time.Second

func requireLogged(t *testing.T, logs *observer.ObservedLogs, msg string) {
	t.Helper()
	if logs.FilterMessage(msg).Len() == 0 {
		t.Errorf("no %q in the log; got %v", msg, logs.All())
	}
}

const registeredSize = 10

// The bytes are absent and the discard that should follow fails; so does the
// overdue sample taken after the batch.
func TestReconcilerLogsAFailedDiscardAndSample(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	seedOverdue(t, ctx, pool, registeredSize)

	logs := reconcileLogged(t, pool, closingProbe{pool: pool})
	requireLogged(t, logs, "failed to discard object")
	requireLogged(t, logs, "failed to sample overdue pending objects")
}

// The bytes are present and match, and the promotion fails.
func TestReconcilerLogsAFailedPromotion(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	seedOverdue(t, ctx, pool, registeredSize)

	logs := reconcileLogged(t, pool, closingProbe{pool: pool, found: true, size: registeredSize})
	requireLogged(t, logs, "failed to promote object")
}

// The bytes break the registration and are deleted, then discarding the row
// on the lock fails: the reconciler must say so, and must not claim the object discarded.
func TestReconcilerLogsAFailedMismatchDiscard(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	seedOverdue(t, ctx, pool, registeredSize)

	logs := reconcileLogged(t, pool, closingProbe{pool: pool, found: true, size: registeredSize + 1, closeOnDelete: true})
	requireLogged(t, logs, "failed to discard mismatched object")
	if n := logs.FilterMessage("discarded object whose stored bytes broke its registration").Len(); n != 0 {
		t.Errorf("claimed %d discards of an object it failed to discard", n)
	}
}
