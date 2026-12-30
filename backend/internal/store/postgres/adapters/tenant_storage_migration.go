package adapters

import (
	"context"
	"errors"
	"fmt"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/tenanth"
	"github.com/oleg-tkachuk/paladin/backend/internal/migstate"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/pgerr"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
)

// Names are supplied by the caller, which has them from the join or from the
// arguments it just used to create the row.
func storageMigrationToDomain(m sqlc.TenantStorageMigration,
	srcBackend, srcBucket, tgtBackend, tgtBucket string,
) tenanth.StorageMigration {
	return tenanth.StorageMigration{
		TenantID:          uuidFrom(m.TenantID),
		SourceBackendName: srcBackend,
		SourceBucketName:  srcBucket,
		TargetBackendName: tgtBackend,
		TargetBucketName:  tgtBucket,
		State:             m.State,
		ObjectsTotal:      m.ObjectsTotal,
		ObjectsCopied:     m.ObjectsCopied,
		Error:             derefStr(m.Error),
		ResourceVersion:   m.ResourceVersion,
		RefusedCollection: m.RefusedCollection,
		CompletedAt:       m.CompletedAt.Time, // zero when NULL
	}
}

// CancelStorageMigration cancels the tenant's migration under its row's lock
// (see tenanth.Repository): the transition is decided on the state read
// there, and counts a failure — attempts grows — so a worker step read before
// it matches nothing. A worker's move holds the row shared, so the cancel
// waits for the moves in flight; a cleanup's delete too.
func (r *TenantRepo) CancelStorageMigration(ctx context.Context, tenantID uuid.UUID, expectedVersion int64, reason string) (tenanth.StorageMigration, error) {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return tenanth.StorageMigration{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := r.q.WithTx(tx)
	tenant := pgUUID(tenantID)

	m, err := qtx.LockLatestStorageMigration(ctx, tenant)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return tenanth.StorageMigration{}, tenanth.ErrStorageMigrationNotFound
	case pgerr.Is(err, pgerr.LockNotAvailable):
		// Only this statement's lock is the migration row a move or a
		// cleanup delete holds shared; a lock timeout further on — a
		// collection being rebound — is something else, and stays a fault.
		return tenanth.StorageMigration{}, pgerr.Withhold(tenanth.ErrStorageMigrationBusy, err)
	case err != nil:
		return tenanth.StorageMigration{}, fmt.Errorf("lock storage migration: %w", err)
	}
	if m.ResourceVersion != expectedVersion {
		return tenanth.StorageMigration{}, fmt.Errorf("%w: storage migration is at %d, not %d",
			tenanth.ErrVersionMismatch, m.ResourceVersion, expectedVersion)
	}
	to, ok := migstate.CancelTo(m.State)
	if !ok {
		return tenanth.StorageMigration{}, fmt.Errorf("%w (state %q)", tenanth.ErrStorageMigrationNotCancellable, m.State)
	}
	read, err := qtx.GetStorageMigration(ctx, tenant)
	if err != nil {
		return tenanth.StorageMigration{}, fmt.Errorf("read storage migration: %w", err)
	}
	var rp worker.Repointed
	if to == migstate.Failed {
		n, err := qtx.FailStorageMigration(ctx, to, &reason, tenant, m.State, m.Attempts)
		if err = cancelApplied(n, err, m.State); err != nil {
			return tenanth.StorageMigration{}, err
		}
	} else {
		rp, err = cancelToRollback(ctx, tx, r.q, read, reason, m.State, m.Attempts)
		if rr, ok := errors.AsType[*worker.RebindRefusedError](err); ok {
			// The rollback took itself back to its savepoint; the refusal
			// is recorded on what is left of the transaction, for the status.
			at := worker.MigrationRead{TenantID: tenantID, State: m.State, Attempts: m.Attempts}
			if rerr := recordRefusal(ctx, qtx, at, rr.Collection, time.Now()); rerr != nil {
				return tenanth.StorageMigration{}, fmt.Errorf("record the refused rebind of %q: %w", rr.Collection, rerr)
			}
			if cerr := tx.Commit(ctx); cerr != nil {
				return tenanth.StorageMigration{}, cerr
			}
			return tenanth.StorageMigration{}, tenanth.RollbackRefused(rr.Collection, err)
		}
		if err != nil {
			return tenanth.StorageMigration{}, err
		}
	}
	got, err := qtx.GetStorageMigration(ctx, tenant)
	if err != nil {
		return tenanth.StorageMigration{}, fmt.Errorf("read the cancelled migration: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return tenanth.StorageMigration{}, err
	}
	out := storageMigrationToDomain(got.TenantStorageMigration, got.SourceBackendName, got.SourceBucketName,
		got.TargetBackendName, got.TargetBucketName)
	out.RepointedCollections = rp.Collections
	return out, nil
}

// cancelApplied is the cancel's transition that changed n rows, err as it
// failed.
func cancelApplied(n int64, err error, from string) error {
	if err != nil {
		return fmt.Errorf("cancel storage migration: %w", err)
	}
	if n == 0 {
		// The row is locked as read: nothing else can have moved it.
		return fmt.Errorf("cancel storage migration: no row moved from %q", from)
	}
	return nil
}

// cancelToRollback moves the migration read in state from to rolling_back and
// points the tenant's uploads back at the source, on a savepoint of tx: as a
// rollback the worker starts does, on the cancel's own transaction. A
// collection the schema refuses to bind back is a *worker.RebindRefusedError,
// with the savepoint rolled back and tx still usable. The target's write
// deadline is the rollback's first pass's to record: this repository does not
// know limits.presign.max_ttl.
func cancelToRollback(ctx context.Context, tx pgx.Tx, q *sqlc.Queries, read sqlc.GetStorageMigrationRow,
	reason, from string, attempts int32,
) (worker.Repointed, error) {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return worker.Repointed{}, fmt.Errorf("cancel storage migration: %w", err)
	}
	defer func() { _ = sp.Rollback(ctx) }()
	qsp := q.WithTx(sp)
	n, err := qsp.StartStorageMigrationRollback(ctx, migstate.RollingBack, &reason, read.TenantStorageMigration.TenantID, from, attempts)
	if err = cancelApplied(n, err, from); err != nil {
		return worker.Repointed{}, err
	}
	source := worker.MigrationBucket{ID: uuidFrom(read.TenantStorageMigration.SourceBucketID),
		BackendID: read.SourceBackendName, Bucket: read.SourceBucketName}
	target := worker.MigrationBucket{ID: uuidFrom(read.TenantStorageMigration.TargetBucketID),
		BackendID: read.TargetBackendName, Bucket: read.TargetBucketName}
	rp, err := repointUploads(ctx, qsp, uuidFrom(read.TenantStorageMigration.TenantID), target, source, worker.LayoutShared)
	if errors.Is(err, worker.ErrRebindRefused) {
		return rp, err
	}
	if err != nil {
		return rp, fmt.Errorf("point the tenant's uploads back at %s: %w", source.Bucket, err)
	}
	return rp, sp.Commit(ctx)
}

// StartStorageMigration provisions the tenant's dedicated bucket (pending,
// tenant-owned) and records the migration in one transaction — a new row, or,
// when the tenant's migration failed, that row reset to start over
// (tenanth.Handler.MigrateTenantStorageLayout says why that is the retry).
//
// Nothing in here may fail on purpose and carry on: a failed statement aborts
// the transaction, and every statement after it fails with 25P02. That is
// how a dedicated bucket left by an earlier attempt used to wedge every later
// start — its unique violation was "tolerated" and the insert after it
// failed. The bucket insert is ON CONFLICT DO NOTHING instead.
func (r *TenantRepo) StartStorageMigration(ctx context.Context, args tenanth.StartStorageMigrationArgs) (tenanth.StorageMigration, error) {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return tenanth.StorageMigration{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := r.q.WithTx(tx)
	tenant := pgUUID(args.TenantID)

	// One start per tenant at a time: the schema has no unique key on
	// tenant_storage_migrations.tenant_id, so without this two concurrent
	// starts both insert, and two concurrent retries both reset. Under the
	// lock, the checks below see what the previous holder committed.
	layout, err := qtx.LockTenantForStorageMigration(ctx, tenant)
	if errors.Is(err, pgx.ErrNoRows) {
		return tenanth.StorageMigration{}, tenanth.ErrTenantNotShared
	} else if err != nil {
		return tenanth.StorageMigration{}, fmt.Errorf("lock tenant: %w", err)
	}
	if layout != sqlc.TenantStorageLayoutShared {
		// A migration rebound the tenant since the handler looked.
		return tenanth.StorageMigration{}, tenanth.ErrTenantNotShared
	}
	prev, err := qtx.LatestStorageMigration(ctx, tenant)
	retry := err == nil
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return tenanth.StorageMigration{}, fmt.Errorf("read storage migration: %w", err)
	case prev.State != tenanth.StorageMigrationFailed:
		return tenanth.StorageMigration{}, tenanth.ErrStorageMigrationExists
	}
	targetID, err := ensureMigrationTargetBucket(ctx, tx, qtx, args)
	if err != nil {
		return tenanth.StorageMigration{}, err
	}
	// A target whose provisioning failed — most likely why the attempt being
	// retried failed — gets a fresh attempt budget from the reconciler.
	if err := qtx.ResetFailedTargetBucketProvision(ctx, targetID); err != nil {
		return tenanth.StorageMigration{}, fmt.Errorf("reset dedicated bucket provisioning: %w", err)
	}

	var m sqlc.TenantStorageMigration
	if retry {
		m, err = qtx.RetryFailedStorageMigration(ctx, args.CleanupRetentionSeconds, prev.ID,
			args.SourceBackendName, args.SourceBucketName, args.TargetBackendName, args.TargetBucketName)
		if errors.Is(err, pgx.ErrNoRows) {
			// No longer 'failed' (or a bucket vanished): someone else's start won.
			return tenanth.StorageMigration{}, tenanth.ErrStorageMigrationExists
		}
	} else {
		m, err = qtx.CreateStorageMigration(ctx, tenant,
			args.SourceBackendName, args.SourceBucketName, args.TargetBackendName, args.TargetBucketName,
			args.CleanupRetentionSeconds)
	}
	if err != nil {
		return tenanth.StorageMigration{}, fmt.Errorf("record storage migration: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return tenanth.StorageMigration{}, err
	}
	return storageMigrationToDomain(m, args.SourceBackendName, args.SourceBucketName,
		args.TargetBackendName, args.TargetBucketName), nil
}

// ensureMigrationTargetBucket creates the tenant's dedicated bucket row, or
// finds the one an earlier attempt created, and returns its id. The name is
// derived from the tenant id, so it is predictable: a bucket by that name
// that this tenant does not exclusively own is refused, never adopted —
// taking it would put this tenant's objects where another tenant reads, or
// another tenant's storage under this one. "Exclusively" is checked across
// tenants, not trusted to the tenancy trigger: that trigger guards a
// collection's binding, but a bucket's owner can be changed after other
// tenants bound to it.
func ensureMigrationTargetBucket(ctx context.Context, tx pgx.Tx, qtx *sqlc.Queries, args tenanth.StartStorageMigrationArgs) (pgtype.UUID, error) {
	tenant := pgUUID(args.TenantID)
	if err := qtx.EnsureStorageMigrationTargetBucket(ctx, args.TargetBucketName, tenant, args.TargetBackendName); err != nil {
		return pgtype.UUID{}, fmt.Errorf("provision dedicated bucket: %w", err)
	}

	// The other tenants' collections and default bindings are what is being
	// looked for, and the connection is scoped to this tenant: widen the read
	// for this one statement (transaction-local, put back right after).
	// The policies admit the flag for reads only, never writes.
	if _, err := tx.Exec(ctx, `SELECT set_config('paladin.cross_tenant', 'on', true)`); err != nil {
		return pgtype.UUID{}, err
	}
	b, err := qtx.StorageMigrationTargetBucket(ctx, tenant, args.TargetBackendName, args.TargetBucketName)
	if _, resetErr := tx.Exec(ctx, `SELECT set_config('paladin.cross_tenant', '', true)`); resetErr != nil && err == nil {
		err = resetErr
	}
	if errors.Is(err, pgx.ErrNoRows) {
		// ON CONFLICT inserted nothing and there is nothing there: the
		// backend is unknown.
		return pgtype.UUID{}, fmt.Errorf("provision dedicated bucket: storage backend %q not found", args.TargetBackendName)
	} else if err != nil {
		return pgtype.UUID{}, fmt.Errorf("read dedicated bucket: %w", err)
	}

	switch {
	case !b.OwnerTenantID.Valid || b.OwnerTenantID != tenant:
		return pgtype.UUID{}, fmt.Errorf("%w: %s/%s is not owned by this tenant",
			tenanth.ErrTargetBucketUnusable, args.TargetBackendName, args.TargetBucketName)
	case b.UsedByOtherTenant:
		return pgtype.UUID{}, fmt.Errorf("%w: %s/%s is bound by another tenant",
			tenanth.ErrTargetBucketUnusable, args.TargetBackendName, args.TargetBucketName)
	case b.PublicRead:
		return pgtype.UUID{}, fmt.Errorf("%w: %s/%s is public",
			tenanth.ErrTargetBucketUnusable, args.TargetBackendName, args.TargetBucketName)
	case b.ProvisionState != "pending" && b.ProvisionState != "ready" && b.ProvisionState != "failed":
		return pgtype.UUID{}, fmt.Errorf("%w: %s/%s is %s",
			tenanth.ErrTargetBucketUnusable, args.TargetBackendName, args.TargetBucketName, b.ProvisionState)
	}
	return b.ID, nil
}

// TenantSourceBucket returns the single (backend, bucket) the tenant's
// private collections currently bind to. Shared tenants normally have exactly
// one; zero means no private collections (nothing to migrate from), more than
// one means the tenant spans buckets (unsupported in slice 1). Public
// collections are not counted: the migration leaves them in place.
func (r *TenantRepo) TenantSourceBucket(ctx context.Context, tenantID uuid.UUID) (string, string, error) {
	rows, err := r.q.TenantCollectionBuckets(ctx, pgUUID(tenantID))
	if err != nil {
		return "", "", err
	}
	switch len(rows) {
	case 0:
		return "", "", tenanth.ErrNoCollectionsToMigrate
	case 1:
		return rows[0].BackendName, rows[0].BucketName, nil
	default:
		return "", "", tenanth.ErrSourceBucketAmbiguous
	}
}

func (r *TenantRepo) GetStorageMigration(ctx context.Context, tenantID uuid.UUID) (tenanth.StorageMigration, error) {
	m, err := r.q.GetStorageMigration(ctx, pgUUID(tenantID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return tenanth.StorageMigration{}, tenanth.ErrStorageMigrationNotFound
		}
		return tenanth.StorageMigration{}, err
	}
	return storageMigrationToDomain(m.TenantStorageMigration, m.SourceBackendName, m.SourceBucketName, m.TargetBackendName, m.TargetBucketName), nil
}
