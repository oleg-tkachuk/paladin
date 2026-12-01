//go:build integration

// LifecycleHardDeleter against real Postgres. Validates the full
// sweep: ListHardDeletable → storage.DeleteObject (recorded by
// fake) → HardDeleteObjectIfStillDeleted with OCC guard.
//
// Why integration: the OCC guard runs against a real
// resource_version that PostgreSQL's BEFORE-UPDATE trigger bumps on
// Restore. Mocking the trigger would lose the property under test.
package integration

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/oleg-tkachuk/paladin/backend/internal/eventtype"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
	"github.com/oleg-tkachuk/paladin/backend/internal/storage/storagepath"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
	"github.com/oleg-tkachuk/paladin/backend/tests/integration/pgharness"
)

// TestHardDelete_FullSweep: one DELETED row past the cooling-off
// window — worker calls storage.DeleteObject AND removes the DB row.
func TestHardDelete_FullSweep(t *testing.T) {
	h := pgharness.Setup(t)
	tenantID := mustCreateTenant(t, h.PoolMigrate, "hd-tenant")
	mustCreateCollection(t, h.PoolMigrate, tenantID, "docs")
	objectID := mustInsertAvailableObject(t, h.PoolMigrate, tenantID, "docs", "deletable")

	// Soft-delete with terminated_at well in the past so the worker
	// picks it up on the next sweep regardless of TTL.
	mustSoftDeleteWithBackdate(t, h.PoolMigrate, objectID, 24*time.Hour)

	storage := &recordingStorage{}
	w := &worker.LifecycleHardDeleter{
		Q:         sqlc.New(h.PoolMigrate),
		Pool:      h.PoolMigrate,
		Storage:   storage,
		TTL:       1 * time.Hour, // anything < 24h triggers the row
		BatchSize: 100,
	}
	if err := w.Sweep(context.Background()); err != nil {
		t.Fatalf("Sweep = %v, want nil on a clean hard-delete", err)
	}

	storage.mu.Lock()
	calls := append([]recordedDelete(nil), storage.calls...)
	storage.mu.Unlock()
	if len(calls) != 1 {
		t.Fatalf("storage DELETE calls = %d, want 1: %+v", len(calls), calls)
	}
	if calls[0].bucket != "paladin-test" || !strings.HasSuffix(calls[0].path.String(), "/deletable") {
		t.Errorf("storage call = %+v", calls[0])
	}

	// DB row must be gone, and the bytes' debt settled.
	if exists := mustObjectExists(t, h.PoolMigrate, objectID); exists {
		t.Errorf("DB row still present after hard-delete")
	}
	if n := pendingPurges(t, h.PoolMigrate, objectID); n != 0 {
		t.Errorf("pending_purges rows = %d, want 0 once the bytes are gone", n)
	}
}

// purgedEvents records the events a sweep emits, without an outbox.
type purgedEvents struct{ got []worker.Event }

func (p *purgedEvents) RecordTx(_ context.Context, _ pgx.Tx, _ string, evt worker.Event) error {
	p.got = append(p.got, evt)
	return nil
}

// TestHardDelete_PurgedEventNamesTheBackendAsEveryProducerDoes: the
// lifecycle's paladin.object.purged names the backend under the key the
// object handler and the purge drainer use. It used to say "backend", so a
// subscriber reading backend_id found nothing on a lifecycle purge.
func TestHardDelete_PurgedEventNamesTheBackendAsEveryProducerDoes(t *testing.T) {
	h := pgharness.Setup(t)
	tenantID := mustCreateTenant(t, h.PoolMigrate, "hd-purged-key")
	mustCreateCollection(t, h.PoolMigrate, tenantID, "docs")
	objectID := mustInsertAvailableObject(t, h.PoolMigrate, tenantID, "docs", "keyed")
	mustSoftDeleteWithBackdate(t, h.PoolMigrate, objectID, 24*time.Hour)

	events := &purgedEvents{}
	w := &worker.LifecycleHardDeleter{
		Q: sqlc.New(h.PoolMigrate), Pool: h.PoolMigrate, Storage: &recordingStorage{},
		Events: events, TTL: time.Hour, BatchSize: 100,
	}
	if err := w.Sweep(context.Background()); err != nil {
		t.Fatalf("Sweep = %v", err)
	}
	if len(events.got) != 1 || events.got[0].Type != eventtype.ObjectPurged {
		t.Fatalf("events = %+v, want one %s", events.got, eventtype.ObjectPurged)
	}
	p := events.got[0].Payload
	if got := p[eventtype.PayloadBackendID]; got != "primary" {
		t.Errorf("payload[%s] = %v, want the row's backend; payload %v", eventtype.PayloadBackendID, got, p)
	}
	if _, stale := p["backend"]; stale {
		t.Errorf("payload still carries the old key %q: %v", "backend", p)
	}
}

// TestHardDelete_RLSPoolFindsNothing pins the reaper-RLS invariant behind the
// whole class of "cross-tenant reaper silently no-ops" bugs: a LifecycleHardDeleter
// wired to the RLS paladin_app pool with NO tenant GUC (exactly a background reaper's
// context) sweeps ZERO objects — RLS hides every row — while the same sweep on the
// BYPASSRLS pool reclaims it. Guards serve_worker's reaper-pool wiring: reapers
// MUST run on the BYPASSRLS pool, never deps.Pool.
func TestHardDelete_RLSPoolFindsNothing(t *testing.T) {
	h := pgharness.Setup(t)
	tenantID := mustCreateTenant(t, h.PoolMigrate, "rls-reaper")
	mustCreateCollection(t, h.PoolMigrate, tenantID, "docs")
	objectID := mustInsertAvailableObject(t, h.PoolMigrate, tenantID, "docs", "leaky")
	mustSoftDeleteWithBackdate(t, h.PoolMigrate, objectID, 24*time.Hour)

	// Shared harness assertion: the seeded object is cross-tenant-invisible on a
	// GUC-less paladin_app pool — the root reason the reaper must run on BYPASSRLS.
	h.AssertRLSHidesCrossTenant(t, `SELECT count(*) FROM objects WHERE id = $1`, objectID)

	sweptCount := func(pool *pgxpool.Pool) int {
		st := &recordingStorage{}
		w := &worker.LifecycleHardDeleter{Q: sqlc.New(pool), Pool: pool, Storage: st, TTL: time.Hour, BatchSize: 100}
		if err := w.Sweep(context.Background()); err != nil { // bare ctx → no paladin.tenant_id GUC
			t.Errorf("Sweep = %v, want nil", err)
		}
		st.mu.Lock()
		defer st.mu.Unlock()
		return len(st.calls)
	}

	// BUG condition: RLS pool + no GUC → RLS returns zero hard-deletable rows.
	if n := sweptCount(h.PoolApp); n != 0 {
		t.Fatalf("RLS pool (no tenant GUC) swept %d objects; want 0 — a reaper on the RLS pool must find nothing", n)
	}
	if !mustObjectExists(t, h.PoolMigrate, objectID) {
		t.Fatal("object hard-deleted via the RLS pool; RLS should have hidden it entirely")
	}
	// FIX: BYPASSRLS pool reclaims the same object cross-tenant.
	if n := sweptCount(h.PoolMigrate); n != 1 {
		t.Fatalf("BYPASSRLS pool swept %d objects; want 1", n)
	}
}

// TestHardDelete_RestoreWinsRace: the row is Restored after the sweep listed
// it. The version-gated delete then finds nothing, and the bytes must be left
// alone: deleting them first, as the worker used to, stranded the restored
// object with no bytes.
func TestHardDelete_RestoreWinsRace(t *testing.T) {
	h := pgharness.Setup(t)
	tenantID := mustCreateTenant(t, h.PoolMigrate, "hd-restore")
	mustCreateCollection(t, h.PoolMigrate, tenantID, "docs")
	objectID := mustInsertAvailableObject(t, h.PoolMigrate, tenantID, "docs", "racy")
	mustSoftDeleteWithBackdate(t, h.PoolMigrate, objectID, 24*time.Hour)

	q := sqlc.New(h.PoolMigrate)
	rows, err := q.ListHardDeletable(context.Background(), pgxTimestamp(time.Now().Add(-1*time.Hour)), nil, 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("seed list: rows=%d err=%v", len(rows), err)
	}
	if err := statemachine.New(h.PoolMigrate).Restore(context.Background(), objectID); err != nil {
		t.Fatalf("restore: %v", err)
	}

	storage := &recordingStorage{}
	w := &worker.LifecycleHardDeleter{Q: q, Pool: h.PoolMigrate, Storage: storage}
	// The row as listed, before the restore. Losing the race is not a failure.
	if err := w.Reclaim(context.Background(), rows[0]); err != nil {
		t.Errorf("Reclaim = %v, want nil for a row restored since it was listed", err)
	}

	if !mustObjectExists(t, h.PoolMigrate, objectID) {
		t.Error("the restored row was deleted")
	}
	storage.mu.Lock()
	defer storage.mu.Unlock()
	if len(storage.calls) != 0 {
		t.Errorf("storage DELETE calls = %d, want 0: the restored object's bytes were deleted", len(storage.calls))
	}
	if n := pendingPurges(t, h.PoolMigrate, objectID); n != 0 {
		t.Errorf("pending_purges rows = %d, want 0 for a restored object", n)
	}
}

// TestHardDelete_StorageFailureLeavesADebt: S3 refuses the delete. The row is
// already gone, so the bytes must stay recorded for PurgeDrainer to retry.
func TestHardDelete_StorageFailureLeavesADebt(t *testing.T) {
	h := pgharness.Setup(t)
	tenantID := mustCreateTenant(t, h.PoolMigrate, "hd-s3-down")
	mustCreateCollection(t, h.PoolMigrate, tenantID, "docs")
	objectID := mustInsertAvailableObject(t, h.PoolMigrate, tenantID, "docs", "stuck")
	mustSoftDeleteWithBackdate(t, h.PoolMigrate, objectID, 24*time.Hour)

	storage := &recordingStorage{err: errors.New("simulated S3 outage")}
	w := &worker.LifecycleHardDeleter{
		Q: sqlc.New(h.PoolMigrate), Pool: h.PoolMigrate, Storage: storage,
		TTL: time.Hour, BatchSize: 100,
	}
	if err := w.Sweep(context.Background()); err == nil {
		t.Error("Sweep = nil after a failed storage delete, want the failure")
	}

	if mustObjectExists(t, h.PoolMigrate, objectID) {
		t.Error("row still present: the row goes first, the bytes after")
	}
	if n := pendingPurges(t, h.PoolMigrate, objectID); n != 1 {
		t.Errorf("pending_purges rows = %d, want 1 so the bytes are retried", n)
	}
}

// TestHardDelete_SettlesAnUnaddressableKeyWithoutADelete: a row's key from
// before the key contract names no bytes of its own, so a delete could never
// succeed. The row goes and its debt settles with no storage call, rather
// than being retried for ever.
func TestHardDelete_SettlesAnUnaddressableKeyWithoutADelete(t *testing.T) {
	h := pgharness.Setup(t)
	tenantID := mustCreateTenant(t, h.PoolMigrate, "hd-legacy")
	mustCreateCollection(t, h.PoolMigrate, tenantID, "docs")
	objectID := mustInsertAvailableObject(t, h.PoolMigrate, tenantID, "docs", "legacy")
	if _, err := h.PoolMigrate.Exec(context.Background(),
		`ALTER TABLE objects DISABLE TRIGGER objects_keep_storage_key`); err != nil {
		t.Fatal(err)
	}
	if _, err := h.PoolMigrate.Exec(context.Background(),
		`UPDATE objects SET storage_key = tenant_id::text || '/docs/legacy//key' WHERE id = $1`, objectID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.PoolMigrate.Exec(context.Background(),
		`ALTER TABLE objects ENABLE TRIGGER objects_keep_storage_key`); err != nil {
		t.Fatal(err)
	}
	mustSoftDeleteWithBackdate(t, h.PoolMigrate, objectID, 24*time.Hour)

	storage := &recordingStorage{err: errors.New("must not be called")}
	w := &worker.LifecycleHardDeleter{
		Q: sqlc.New(h.PoolMigrate), Pool: h.PoolMigrate, Storage: storage,
		TTL: time.Hour, BatchSize: 100,
	}
	if err := w.Sweep(context.Background()); err != nil {
		t.Fatalf("Sweep = %v, want nil", err)
	}
	if len(storage.calls) != 0 {
		t.Errorf("storage deletes = %d for a key StoredPath refuses, want 0", len(storage.calls))
	}
	if mustObjectExists(t, h.PoolMigrate, objectID) {
		t.Error("row still present after the hard delete")
	}
	if n := pendingPurges(t, h.PoolMigrate, objectID); n != 0 {
		t.Errorf("pending_purges rows = %d, want 0: an unaddressable debt settles", n)
	}
}

// ─── helpers ────────────────────────────────────────────────────────

type recordedDelete struct {
	bucket string
	path   storagepath.Path
}

type recordingStorage struct {
	mu    sync.Mutex
	calls []recordedDelete
	err   error // returned by every DeleteObject when set
}

func (s *recordingStorage) DeleteObject(_ context.Context, _ string, bucket string, path storagepath.Path) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, recordedDelete{bucket: bucket, path: path})
	return s.err
}

// pendingPurges counts the byte-reclaim debts recorded for objectID.
func pendingPurges(t *testing.T, pool *pgxpool.Pool, objectID uuid.UUID) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM pending_purges WHERE object_id = $1`, objectID).Scan(&n); err != nil {
		t.Fatalf("count pending_purges: %v", err)
	}
	return n
}

// mustSoftDeleteWithBackdate flips the row to DELETED with a
// terminated_at value in the past so the worker's cooling-off
// window doesn't gate the test.
func mustSoftDeleteWithBackdate(t *testing.T, pool *pgxpool.Pool, objectID uuid.UUID, backdate time.Duration) {
	t.Helper()
	// Postgres interval cast: "<seconds> seconds" parses reliably
	// across versions; time.Duration.String() ("24h0m0s") doesn't.
	intervalSec := int64(backdate.Seconds())
	_, err := pool.Exec(context.Background(), `
        UPDATE objects
        SET state = 'DELETED',
            terminated_at = now() - ($2::bigint || ' seconds')::interval
        WHERE id = $1
    `, objectID, intervalSec)
	if err != nil {
		t.Fatalf("backdate soft-delete: %v", err)
	}
}

func mustObjectExists(t *testing.T, pool *pgxpool.Pool, objectID uuid.UUID) bool {
	t.Helper()
	var exists bool
	if err := pool.QueryRow(context.Background(),
		`SELECT EXISTS(SELECT 1 FROM objects WHERE id = $1)`, objectID,
	).Scan(&exists); err != nil {
		t.Fatalf("exists check: %v", err)
	}
	return exists
}

// pgxTimestamp wraps time.Time into the pgtype.Timestamptz the sqlc
// generated signatures take.
func pgxTimestamp(t time.Time) pgtypeTS {
	return pgtypeTS{Time: t, Valid: true}
}

// pgtypeTS aliases pgtype.Timestamptz so the import lives in one
// place; the helper stays terse.
type pgtypeTS = pgtype.Timestamptz
