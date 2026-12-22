//go:build integration

package components

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/tenanth"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
)

// cancelReason is what the tests record a cancel with.
const cancelReason = "cancelled by an operator"

func (f publicMigrationFixture) tenantRepo() *adapters.TenantRepo {
	return adapters.NewTenantRepo(sqlc.New(f.pool), f.pool)
}

// status is the tenant's migration as GetTenantStorageMigration reads it.
func (f publicMigrationFixture) status(t *testing.T, ctx context.Context) tenanth.StorageMigration {
	t.Helper()
	m, err := f.tenantRepo().GetStorageMigration(ctx, f.tenant)
	if err != nil {
		t.Fatalf("read the migration: %v", err)
	}
	return m
}

// cancel cancels the tenant's migration at the version read.
func (f publicMigrationFixture) cancel(ctx context.Context, version int64) (tenanth.StorageMigration, error) {
	return f.tenantRepo().CancelStorageMigration(ctx, f.tenant, version, cancelReason)
}

// assertAllInSource checks every object of the tenant is placed in the
// source.
func (f publicMigrationFixture) assertAllInSource(t *testing.T, ctx context.Context) {
	t.Helper()
	var elsewhere int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM objects o JOIN buckets b ON b.id = o.placement_bucket_id
		WHERE o.tenant_id = $1 AND b.name <> $2`, f.tenant, f.private).Scan(&elsewhere); err != nil {
		t.Fatalf("count objects outside the source: %v", err)
	}
	if elsewhere != 0 {
		t.Fatalf("%d objects placed outside the source after the cancel", elsewhere)
	}
}

// A migration cancelled midway rolls back: the version read before a pass
// still applies, the objects already moved move back, and the migration
// fails with the tenant shared and every object in the source.
func TestStorageMigrationCancelMidway(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := seedPublicMigrationFixture(t, ctx)
	f.addCollection(t, ctx, "docs", f.private, false)
	f.addCollection(t, ctx, "more", f.private, false)
	f.registerUpload(t, ctx, pendingKey, f.private)
	f.enterMoving(t, ctx)
	read := f.status(t, ctx)
	w := f.deadlinesWorker(time.Now)
	f.tick(t, ctx, w)
	if r := f.row(t, ctx, f.objectID(t, ctx, "docs", "obj-1")); r.placed != f.dedicated {
		t.Fatalf("obj-1 placed in %s before the cancel, want the target", r.placed)
	}
	if got := f.status(t, ctx).ResourceVersion; got != read.ResourceVersion {
		t.Fatalf("a pass's progress moved the version %d -> %d", read.ResourceVersion, got)
	}

	m, err := f.cancel(ctx, read.ResourceVersion)
	if err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if m.State != worker.MigStateRollingBack || m.Error != cancelReason || m.ResourceVersion == read.ResourceVersion {
		t.Fatalf("cancelled migration %+v, want rolling_back with the reason and a new version", m)
	}
	f.expireURLsBy(t, ctx, 2*deadlinesPendingGrace)
	f.settleWithGraces(t, ctx)
	f.tickUntil(t, ctx, w, worker.MigStateFailed)
	f.assertOnSource(t, ctx, "docs", "more")
	f.assertAllInSource(t, ctx)
}

// A completed migration is cancelled until it is cleaned: its objects move
// back from the target, and its completion is forgotten.
func TestStorageMigrationCancelCompleted(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := seedPublicMigrationFixture(t, ctx)
	f.addCollection(t, ctx, "docs", f.private, false)
	f.enterMoving(t, ctx)
	w := f.deadlinesWorker(time.Now)
	f.tickUntil(t, ctx, w, worker.MigStateCompleted)

	if _, err := f.cancel(ctx, f.status(t, ctx).ResourceVersion); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	var completed, cleanupAfter bool
	if err := f.pool.QueryRow(ctx, `SELECT completed_at IS NOT NULL, cleanup_after IS NOT NULL
		FROM tenant_storage_migrations WHERE tenant_id = $1`, f.tenant).Scan(&completed, &cleanupAfter); err != nil {
		t.Fatalf("read the migration: %v", err)
	}
	if completed || cleanupAfter {
		t.Fatal("the cancelled migration kept its completion")
	}
	f.tickUntil(t, ctx, w, worker.MigStateFailed)
	f.assertOnSource(t, ctx, "docs")
	f.assertAllInSource(t, ctx)
}

// A provisioning migration had nothing pointed at its target: the cancel
// fails it at once, settled, and the worker never passes it.
func TestStorageMigrationCancelProvisioning(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := seedPublicMigrationFixture(t, ctx)
	f.addCollection(t, ctx, "docs", f.private, false)
	if err := f.startRaw(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	m, err := f.cancel(ctx, f.status(t, ctx).ResourceVersion)
	if err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if m.State != worker.MigStateFailed || !f.settled(t, ctx) || f.listed(t, ctx) {
		t.Fatalf("cancelled provisioning migration %s, settled %v, listed %v; want failed, settled, not listed",
			m.State, f.settled(t, ctx), f.listed(t, ctx))
	}
	if got := f.boundTo(t, ctx, "docs"); got != f.private || f.layout(t, ctx) != "shared" {
		t.Fatalf("docs bound to %s, layout %s; want the source, shared", got, f.layout(t, ctx))
	}
}

// A cancel applies only to the version read, and only to a state that takes
// one: rolling back, failed and cleaned are refused, as is a version read
// before the worker moved the migration on.
func TestStorageMigrationCancelRefusals(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := seedPublicMigrationFixture(t, ctx)
	f.addCollection(t, ctx, "docs", f.private, false)
	if _, err := f.cancel(ctx, 1); !errors.Is(err, tenanth.ErrStorageMigrationNotFound) {
		t.Fatalf("cancel with no migration: %v, want ErrStorageMigrationNotFound", err)
	}
	if err := f.start(t, ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	stale := f.status(t, ctx).ResourceVersion
	f.tickUntil(t, ctx, f.deadlinesWorker(time.Now), worker.MigStateMoving)
	if _, err := f.cancel(ctx, stale); !errors.Is(err, tenanth.ErrVersionMismatch) {
		t.Fatalf("cancel at the provisioning version after the move to moving: %v, want ErrVersionMismatch", err)
	}
	if state := f.migrationState(t, ctx); state != worker.MigStateMoving {
		t.Fatalf("a refused cancel moved the migration to %s", state)
	}

	for _, state := range []string{worker.MigStateRollingBack, worker.MigStateFailed, worker.MigStateCleaned} {
		mustExec(t, ctx, f.pool, `UPDATE tenant_storage_migrations SET state = $2 WHERE tenant_id = $1`, f.tenant, state)
		if _, err := f.cancel(ctx, f.status(t, ctx).ResourceVersion); !errors.Is(err, tenanth.ErrStorageMigrationNotCancellable) {
			t.Errorf("cancel of a %s migration: %v, want ErrStorageMigrationNotCancellable", state, err)
		}
	}
}

// busyLockTimeout is the lock_timeout the cancel runs with while a move holds
// the migration row: far shorter than the move, so the cancel gives up first.
const busyLockTimeout = 100 * time.Millisecond

// A cancel that waits out its lock timeout behind a move in flight is
// refused as busy — the move's own text, nothing of the driver's — and
// changes nothing; once the move commits, the same cancel applies.
func TestStorageMigrationCancelWaitsOutAMove(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := seedPublicMigrationFixture(t, ctx)
	f.addCollection(t, ctx, "docs", f.private, false)
	m := f.enterMoving(t, ctx)
	read := f.status(t, ctx)

	cfg := f.pool.Config().Copy()
	cfg.ConnConfig.RuntimeParams["lock_timeout"] = strconv.FormatInt(busyLockTimeout.Milliseconds(), 10)
	short, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("open the short-timeout pool: %v", err)
	}
	t.Cleanup(short.Close)

	holding, release := make(chan struct{}), make(chan struct{})
	moved := make(chan error, 1)
	candidate := worker.MoveCandidate{ID: f.objectID(t, ctx, "docs", "obj-1")}
	go func() {
		repo := adapters.NewStorageMigrationRepo(sqlc.New(f.pool), f.pool)
		_, err := repo.MoveObject(ctx, m.Read(), m.Source, m.Target, candidate,
			func(context.Context, worker.MoveCandidate) (worker.Moved, error) {
				close(holding)
				<-release
				return worker.Moved{}, nil
			})
		moved <- err
	}()
	select {
	case <-holding:
	case err := <-moved:
		t.Fatalf("the move ended without holding the migration row: %v", err)
	}

	_, err = adapters.NewTenantRepo(sqlc.New(short), short).CancelStorageMigration(ctx, f.tenant, read.ResourceVersion, cancelReason)
	close(release)
	if !errors.Is(err, tenanth.ErrStorageMigrationBusy) {
		t.Fatalf("cancel behind a move = %v, want ErrStorageMigrationBusy", err)
	}
	if err.Error() != tenanth.ErrStorageMigrationBusy.Error() {
		t.Errorf("cancel refused with %q, want the busy text alone", err.Error())
	}
	if err := <-moved; err != nil {
		t.Fatalf("the move: %v", err)
	}
	if state := f.migrationState(t, ctx); state != worker.MigStateMoving {
		t.Fatalf("a busy cancel moved the migration to %s", state)
	}
	if _, err := f.cancel(ctx, read.ResourceVersion); err != nil {
		t.Fatalf("cancel after the move: %v", err)
	}
}

// A rollback the schema refuses to switch back is reported as what it is:
// the worker records the collection and leaves the migration alone for the
// back-off, and the operator's cancel is refused naming it, the record kept.
// The schema refuses because the migration's source is a public bucket, and
// a private collection may not bind to one.
func TestStorageMigrationRefusedRollback(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := seedPublicMigrationFixture(t, ctx)
	f.addCollection(t, ctx, "docs", f.private, false)
	if _, err := sqlc.New(f.pool).CreateStorageMigration(ctx, pgtype.UUID{Bytes: f.tenant, Valid: true},
		f.backend, f.public, f.backend, f.private, 0); err != nil {
		t.Fatalf("create migration: %v", err)
	}
	mustExec(t, ctx, f.pool, `UPDATE tenant_storage_migrations SET state = 'moving' WHERE tenant_id = $1`, f.tenant)
	// The target leaving ready is what makes the worker roll back.
	mustExec(t, ctx, f.pool, `UPDATE buckets SET provision_state = 'failed' WHERE name = $1`, f.private)
	read := f.status(t, ctx)

	w := f.deadlinesWorker(time.Now)
	f.tick(t, ctx, w)
	got := f.status(t, ctx)
	if got.State != worker.MigStateMoving || got.RefusedCollection != "docs" || got.ResourceVersion != read.ResourceVersion {
		t.Fatalf("after a refused rollback: state %s, refused %q, version %d; want moving, docs, %d",
			got.State, got.RefusedCollection, got.ResourceVersion, read.ResourceVersion)
	}
	if m := f.active(t, ctx); m.RefusedAt.IsZero() {
		t.Fatal("the worker lists no time for the refusal it is to back off from")
	}

	// The cancel records the refusal itself, not only the worker.
	mustExec(t, ctx, f.pool, `UPDATE tenant_storage_migrations SET refused_collection = '', refused_at = NULL
		WHERE tenant_id = $1`, f.tenant)
	_, err := f.cancel(ctx, read.ResourceVersion)
	if rr, ok := errors.AsType[*tenanth.RollbackRefusedError](err); !ok || rr.Collection != "docs" {
		t.Fatalf("cancel = %v, want the rollback refused naming docs", err)
	}
	got = f.status(t, ctx)
	if got.State != worker.MigStateMoving || got.RefusedCollection != "docs" {
		t.Fatalf("after a refused cancel: state %s, refused %q; want moving, docs", got.State, got.RefusedCollection)
	}
	if bucket := f.boundTo(t, ctx, "docs"); bucket != f.private {
		t.Errorf("docs bound to %s after a refused cancel, want %s", bucket, f.private)
	}

	// Once nothing refuses it — here the collection is gone — the worker's
	// next try past the back-off rolls back, and the record is forgotten.
	mustExec(t, ctx, f.pool, `DELETE FROM objects WHERE tenant_id = $1`, f.tenant)
	mustExec(t, ctx, f.pool, `DELETE FROM collections WHERE tenant_id = $1 AND name = 'docs'`, f.tenant)
	f.tick(t, ctx, f.deadlinesWorker(func() time.Time { return time.Now().Add(worker.DefaultRefusedRebindBackoff) }))
	got = f.status(t, ctx)
	if got.State != worker.MigStateRollingBack || got.RefusedCollection != "" {
		t.Fatalf("after the back-off with nothing refusing: state %s, refused %q; want rolling_back, none",
			got.State, got.RefusedCollection)
	}
}

// A worker step read before the cancel applies nothing after it: not a move,
// and not a cleanup's delete of a source copy the rollback needs back.
func TestStorageMigrationCancelFencesTheWorker(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := seedPublicMigrationFixture(t, ctx)
	f.addCollection(t, ctx, "docs", f.private, false)
	f.enterMoving(t, ctx)
	f.tickUntil(t, ctx, f.deadlinesWorker(time.Now), worker.MigStateCompleted)
	m := f.active(t, ctx)
	if _, err := f.cancel(ctx, f.status(t, ctx).ResourceVersion); err != nil {
		t.Fatalf("cancel: %v", err)
	}

	repo := adapters.NewStorageMigrationRepo(sqlc.New(f.pool), f.pool)
	deleted := false
	err := repo.AdvanceCleanup(ctx, m.Read(), "docs", "obj-1", func(context.Context) error { deleted = true; return nil })
	if !errors.Is(err, worker.ErrMigrationMoved) || deleted {
		t.Fatalf("cleanup read before the cancel: %v, deleted %v; want ErrMigrationMoved and no delete", err, deleted)
	}
	copied := false
	_, err = repo.MoveObject(ctx, m.Read(), m.Target, m.Source, worker.MoveCandidate{ID: f.objectID(t, ctx, "docs", "obj-1")},
		func(context.Context, worker.MoveCandidate) (worker.Moved, error) {
			copied = true
			return worker.Moved{}, nil
		})
	if !errors.Is(err, worker.ErrMigrationMoved) || copied {
		t.Fatalf("move read before the cancel: %v, copied %v; want ErrMigrationMoved and no copy", err, copied)
	}
}
