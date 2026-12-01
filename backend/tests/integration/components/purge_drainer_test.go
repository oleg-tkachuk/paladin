//go:build integration

package components

import (
	"context"
	"errors"
	"testing"
	"time"
	"uuid"

	"github.com/oleg-tkachuk/paladin/backend/tests/objectrow"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/storage/storagepath"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
)

// The drainer is the retry half of the byte-reclaim outbox: it drains
// pending_purges rows written by permanent deletes whose synchronous storage
// delete failed. Its two obligations are opposites, and both are tested here:
// never drop debt whose bytes might still exist, and never announce
// paladin.object.purged until a storage delete has actually succeeded.

// scriptedDeleter fails a configurable number of times before succeeding, so a
// test can drive the retry curve.
type scriptedDeleter struct {
	failures int
	calls    int
	err      error
	// paths are the paths it was asked to delete, in order.
	paths []storagepath.Path
}

func (d *scriptedDeleter) DeleteObject(_ context.Context, _, _ string, path storagepath.Path) error {
	d.calls++
	d.paths = append(d.paths, path)
	if d.calls <= d.failures {
		return d.err
	}
	return nil
}

func seedPurgeDebt(t *testing.T, ctx context.Context, pool *pgxpool.Pool, f fixture) uuid.UUID {
	t.Helper()
	return seedPurgeDebtAt(t, ctx, pool, f, "k-orphan")
}

// seedPurgeDebtAt owes the bytes of key path in f's collection.
func seedPurgeDebtAt(t *testing.T, ctx context.Context, pool *pgxpool.Pool, f fixture, path string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	mustExec(t, ctx, pool, `
		INSERT INTO pending_purges
		  (id, tenant_id, object_id, bucket_id, collection_name, path, storage_key)
		SELECT $1, $2, $3, c.bucket_id, c.name, $5, `+objectrow.EarlierKey("$2", "c.name", "$5")+`
		  FROM collections c
		 WHERE c.tenant_id = $2 AND c.name = $4`,
		id, f.tenantID, uuid.New(), f.collection, path)
	return id
}

func purgeRowCount(t *testing.T, ctx context.Context, pool *pgxpool.Pool, id uuid.UUID) int64 {
	t.Helper()
	var n int64
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM pending_purges WHERE id = $1`, id).Scan(&n); err != nil {
		t.Fatalf("count purge rows: %v", err)
	}
	return n
}

func purgedEventCount(t *testing.T, ctx context.Context, pool *pgxpool.Pool, tenantID uuid.UUID) int64 {
	t.Helper()
	var n int64
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM event_outbox
		  WHERE tenant_id = $1 AND event_type = 'paladin.object.purged'`, tenantID).Scan(&n); err != nil {
		t.Fatalf("count purged events: %v", err)
	}
	return n
}

// TestPurgeDrainerKeepsDebtWhenStorageFails is the property that makes the
// whole design work. Debt is the only remaining record of where the bytes are
// — the objects row was deleted in the same transaction that wrote it — so
// dropping a row here re-creates the leak this fixes.
func TestPurgeDrainerKeepsDebtWhenStorageFails(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)
	id := seedPurgeDebt(t, ctx, pool, f)

	deleter := &scriptedDeleter{failures: 99, err: errors.New("backend unreachable")}
	d := &worker.PurgeDrainer{
		Pool: pool, Q: sqlc.New(pool), Storage: deleter,
		BatchSize: 10, MaxBackoff: time.Hour, Logger: zap.NewNop(),
	}
	if err := d.Sweep(ctx); err == nil {
		t.Error("Sweep = nil after a failed storage delete, want the failure")
	}

	if got := purgeRowCount(t, ctx, pool, id); got != 1 {
		t.Fatalf("debt rows = %d, want 1 — a failed reclaim must stay owed", got)
	}
	var attempts int32
	var lastErr string
	if err := pool.QueryRow(ctx,
		`SELECT attempts, last_error FROM pending_purges WHERE id = $1`, id).
		Scan(&attempts, &lastErr); err != nil {
		t.Fatalf("read debt row: %v", err)
	}
	if attempts != 1 {
		t.Errorf("attempts = %d, want 1 — the retry curve needs the count to advance", attempts)
	}
	if lastErr == "" {
		t.Error("last_error is empty; an operator debugging a stuck purge has nothing to go on")
	}
	// And nothing was announced, because nothing was reclaimed.
	if got := purgedEventCount(t, ctx, pool, f.tenantID); got != 0 {
		t.Errorf("paladin.object.purged emitted %d times before the bytes were gone", got)
	}
}

// TestPurgeDrainerSettlesAndAnnouncesOnSuccess covers the terminal path: the
// debt clears and paladin.object.purged fires, in that order and atomically.
func TestPurgeDrainerSettlesAndAnnouncesOnSuccess(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)
	id := seedPurgeDebt(t, ctx, pool, f)
	// The drainer records its event on its own transaction; the dispatcher
	// fans it out later (ADR-0044), so the event is counted in event_outbox.
	deleter := &scriptedDeleter{}

	d := &worker.PurgeDrainer{
		Pool: pool, Q: sqlc.New(pool), Storage: deleter,
		Events:    worker.NewEventRecorder(zap.NewNop()),
		BatchSize: 10, MaxBackoff: time.Hour, Logger: zap.NewNop(),
	}
	if err := d.Sweep(ctx); err != nil {
		t.Fatalf("Sweep = %v, want nil on a clean reclaim", err)
	}

	if got := purgeRowCount(t, ctx, pool, id); got != 0 {
		t.Errorf("debt rows = %d, want 0 — a confirmed reclaim must settle", got)
	}
	if got := purgedEventCount(t, ctx, pool, f.tenantID); got != 1 {
		t.Errorf("paladin.object.purged emitted %d times, want 1", got)
	}
	if deleter.calls != 1 {
		t.Errorf("storage delete called %d times, want 1", deleter.calls)
	}
}

// TestPurgeDrainerRetriesUntilSuccess walks the debt through a failure and out
// the other side, proving the backoff schedule does not strand a row. The
// second sweep has to be forced past next_attempt_at, which is what the manual
// reset below stands in for — a real deployment just waits.
func TestPurgeDrainerRetriesUntilSuccess(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)
	id := seedPurgeDebt(t, ctx, pool, f)

	deleter := &scriptedDeleter{failures: 1, err: errors.New("transient")}
	d := &worker.PurgeDrainer{
		Pool: pool, Q: sqlc.New(pool), Storage: deleter,
		BatchSize: 10, MaxBackoff: time.Hour, Logger: zap.NewNop(),
	}

	if err := d.Sweep(ctx); err == nil {
		t.Error("Sweep = nil after a failed storage delete, want the failure")
	}
	if got := purgeRowCount(t, ctx, pool, id); got != 1 {
		t.Fatalf("after the failing sweep debt rows = %d, want 1", got)
	}

	// Fast-forward past the backoff.
	mustExec(t, ctx, pool, `UPDATE pending_purges SET next_attempt_at = now() WHERE id = $1`, id)
	if err := d.Sweep(ctx); err != nil {
		t.Errorf("Sweep = %v, want nil once the delete lands", err)
	}

	if got := purgeRowCount(t, ctx, pool, id); got != 0 {
		t.Errorf("after the succeeding sweep debt rows = %d, want 0", got)
	}
	if deleter.calls != 2 {
		t.Errorf("storage delete called %d times, want 2 (one failure, one success)", deleter.calls)
	}
}

// failingProducer fails every RecordTx: the emit branch of the drainer.
type failingProducer struct{}

func (failingProducer) RecordTx(context.Context, pgx.Tx, string, worker.Event) error {
	return errors.New("event outbox unavailable")
}

// The bytes are gone but the announcement failed: the whole tick must roll
// back, leaving the debt owed, rather than settling silently.
//
// The code states the reason — "an unannounced purge is worse than a repeated
// one, and the repeat is free (idempotent DELETE)" — and nothing checked it.
// Mutation testing found the branch: inverting `if err := w.emitPurged(…); err
// != nil` survived both the package suite and this integration suite, so a
// build that settled the debt without announcing it would have shipped.
//
// What that costs downstream: a consumer of paladin.object.purged is told the
// bytes still exist. The comment on emitPurged says a consumer "can rely on
// the bytes being gone" — the inverse, silently settling, breaks a promise the
// API makes.
func TestPurgeDrainerKeepsDebtWhenTheAnnouncementFails(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)
	id := seedPurgeDebt(t, ctx, pool, f)

	// Storage succeeds — the bytes ARE reclaimed — and only the emit fails.
	// That is the ordering that makes this dangerous: a settle here would
	// record work as announced that nobody heard about.
	d := &worker.PurgeDrainer{
		Pool: pool, Q: sqlc.New(pool),
		Storage:   &scriptedDeleter{},
		Events:    failingProducer{},
		BatchSize: 10, MaxBackoff: time.Hour, Logger: zap.NewNop(),
	}
	if err := d.Sweep(ctx); err == nil {
		t.Error("Sweep = nil after a failed announcement, want the failure")
	}

	if got := purgeRowCount(t, ctx, pool, id); got != 1 {
		t.Fatalf("debt rows = %d, want 1 — the announcement failed, so the tick "+
			"must roll back; settling here loses the only record that the purge "+
			"was never announced", got)
	}
	if got := purgedEventCount(t, ctx, pool, f.tenantID); got != 0 {
		t.Errorf("paladin.object.purged rows = %d, want 0 — the emit failed, so "+
			"nothing may have been written", got)
	}
}

// A debt for a key from before the key contract names no bytes of its own:
// the composer refuses its path, so a delete could never succeed and the
// bytes the old composer put it at may be another object's. It settles
// without a storage call instead of being retried for ever.
func TestPurgeDrainerSettlesAnUnaddressableDebtWithoutADelete(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)
	id := seedPurgeDebtAt(t, ctx, pool, f, "legacy//key")

	deleter := &scriptedDeleter{failures: 99, err: errors.New("must not be called")}
	d := &worker.PurgeDrainer{
		Pool: pool, Q: sqlc.New(pool), Storage: deleter,
		BatchSize: 10, MaxBackoff: time.Hour, Logger: zap.NewNop(),
	}
	if err := d.Sweep(ctx); err != nil {
		t.Fatalf("Sweep = %v, want nil", err)
	}
	if deleter.calls != 0 {
		t.Errorf("storage delete called %d times for a path the composer refuses", deleter.calls)
	}
	if got := purgeRowCount(t, ctx, pool, id); got != 0 {
		t.Errorf("debt rows = %d, want 0 — an unaddressable debt must settle", got)
	}
}
