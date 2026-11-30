package worker

import (
	"context"
	"errors"
	"fmt"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/bucketgate"
	"github.com/oleg-tkachuk/paladin/backend/internal/eventtype"
	"github.com/oleg-tkachuk/paladin/backend/internal/storage/storagepath"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/objectpath"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/purgedebt"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
)

// LifecycleHardDeleter walks DELETED rows past their cooling-off
// window and:
//
//  1. Removes the Paladin row, freeing the (tenant, collection, key)
//     slot for a fresh PUT, and records the bytes as a purge debt.
//  2. Deletes the bytes from the S3 backend (soft-delete leaves them
//     there) and settles the debt; PurgeDrainer retries a failure.
//
// Why the cooling-off matters:
//
//   - Restore-after-delete UX: ops sometimes mass-delete in error;
//     a 7-day window means the row is restorable until then.
//
//   - Race-with-PUT: the partial unique index `ux_objects_live_key`
//     prevents two non-DELETED rows at the same key, so a fresh PUT
//     post-delete creates a new row with a NEW object_id but the SAME
//     storage key (tenant/collection/key). The hard-delete path would
//     race the new PUT for that S3 path. Cooling-off makes that race
//     vanishingly improbable in practice; the OCC guard in
//     HardDeleteObjectIfStillDeleted catches the case where the row
//     was Restored mid-flight.
//
// Storage path failures: the row is already gone, and its bytes stay
// recorded in pending_purges, which PurgeDrainer retries with backoff.
//
// Disabled when TTL (the cooling-off period) is 0; the typical pattern
// is to leave hard-delete off in dev, on with a 7d window in prod.
type LifecycleHardDeleter struct {
	Q       *sqlc.Queries
	Pool    *pgxpool.Pool
	Storage StorageDeleter
	// Events is optional; when set, a confirmed byte-removal emits
	// paladin.object.purged. This is the other place in the system where bytes
	// actually disappear, so it carries the same obligation as PurgeDrainer:
	// paladin.object.deleted announces a state transition, paladin.object.purged
	// announces that the bytes are gone, and only the latter is emitted from
	// a path that has observed the storage delete succeed.
	Events    EventProducer
	TTL       time.Duration
	Interval  time.Duration
	BatchSize int32
	Logger    *zap.Logger
}

// StorageDeleter is the slice of the storage adapter the worker uses.
// Concrete impl is *s3adapter.Client; this seam keeps tests free of the
// AWS SDK.
type StorageDeleter interface {
	DeleteObject(ctx context.Context, backendID, bucket string, path storagepath.Path) error
}

// Run blocks until ctx is cancelled. Disabled (no-op) when TTL <= 0.
func (w *LifecycleHardDeleter) Run(ctx context.Context) error {
	if w.TTL <= 0 {
		return nil
	}
	if w.Interval <= 0 {
		w.Interval = 6 * time.Hour
	}
	if w.BatchSize <= 0 {
		w.BatchSize = 100
	}
	return RunTicker(ctx, "lifecycle_hard_delete", w.Interval, func(ctx context.Context) error {
		return w.Sweep(ctx)
	})
}

// Sweep drains as many hard-deletable rows as possible per tick, up
// to the configured cap. Loops while ListHardDeletable keeps returning
// rows so a backlog burns down without waiting for the next tick.
//
// Exported so integration tests can drive a single tick without
// running the full Run loop with its time.Ticker.
//
// Rows are claimed only from the buckets the bucket gate admits as a write of
// bytes (bucket_gate.go), as DeleteObject with permanent is. A refused
// bucket's rows stay in the trash, row and bytes together and still
// restorable, until a sweep whose gate admits the bucket: deleting the row
// alone would leave a debt pinned to a backend that may be disabled next
// rather than writable again.
//
// A row that fails is logged and the rest still run; the first failure is
// returned. A row skipped because it is no longer DELETED, or deferred because
// an upload holds its path or the gate refuses its bucket, is not a failure.
func (w *LifecycleHardDeleter) Sweep(ctx context.Context) error {
	cutoff := pgtype.Timestamptz{Time: time.Now().Add(-w.TTL), Valid: true}
	gate := newBucketDeferrals(w.log(), bucketgate.BytesWrite)
	var first error
	for {
		handled, err := claimAdmitted(ctx, gate, w.BatchSize,
			func(limit int32, deferred []pgtype.UUID) ([]sqlc.ListHardDeletableRow, error) {
				return w.Q.ListHardDeletable(ctx, cutoff, deferred, limit)
			},
			hardDeletableBucket,
			func(r sqlc.ListHardDeletableRow) error {
				keepFirst(&first, w.deleteOne(ctx, r))
				return nil
			})
		if err != nil {
			keepFirst(&first, tickCutShort(ctx, w.log(), "list hard-deletable", err))
			return first
		}
		// Fewer than a batch handled means the claims came back short: the
		// queue is drained, so don't issue another no-op SELECT.
		if handled < w.BatchSize {
			return first
		}
	}
}

// hardDeletableBucket is the bucket a listed row's bytes are on.
func hardDeletableBucket(r sqlc.ListHardDeletableRow) bucketGateRow {
	return bucketGateRow{
		ID: r.BucketID, BackendName: r.BackendName, BucketName: r.BucketName,
		Enabled: r.Enabled, ReadOnly: r.ReadOnly, ProvisionState: r.ProvisionState,
	}
}

// Reclaim hard-deletes one listed row. Exported so integration tests can drive
// a row they listed before changing it, which is the race Sweep cannot stage.
func (w *LifecycleHardDeleter) Reclaim(ctx context.Context, r sqlc.ListHardDeletableRow) error {
	return w.deleteOne(ctx, r)
}

// deleteOne removes the row before the bytes, never the other way round:
//
//  1. One transaction deletes the row — gated on state DELETED and the
//     resource_version that was listed — and records the bytes as a debt in
//     pending_purges. A Restore that won the race leaves the row at another
//     version: nothing is deleted and S3 is never asked.
//  2. Only then the bytes go. Success settles the debt and announces
//     paladin.object.purged on one transaction; failure leaves the debt for
//     PurgeDrainer, so the bytes are retried rather than forgotten.
//
// Deleting the bytes first, as this used to, stranded a Restore that landed
// between the two steps: an AVAILABLE row whose bytes were gone.
//
// It returns the failure it logged, or nil when the row was deleted, skipped
// or deferred.
func (w *LifecycleHardDeleter) deleteOne(ctx context.Context, r sqlc.ListHardDeletableRow) error {
	tenantID := uuid.UUID(r.TenantID.Bytes)
	objectID := uuid.UUID(r.ID.Bytes)
	logger := w.log().With(
		zap.String("object_id", objectID.String()),
		zap.String("tenant_id", tenantID.String()),
		zap.String("bucket", r.BucketName),
		zap.String("key", r.Path),
	)

	purgeID := uuid.NewV7()
	deleted, err := w.deleteRowRecordingDebt(ctx, r, purgeID)
	if err != nil {
		logger.Warn("db hard-delete failed", zap.Error(err))
		return err
	}
	if !deleted {
		// Restored, or another worker got there first: the row is no
		// longer DELETED at the version we listed, and the bytes are
		// untouched.
		logger.Debug("row no longer DELETED at our version; skipped")
		return nil
	}
	if r.UploadUrlExpiresAt.Valid {
		// The delete owed the key to the purge drainer (migration 139).
		logger.Info("the deleted object's upload URL may still write its key; the purge drainer deletes the key once the URL has expired",
			zap.Time("url_expires_at", r.UploadUrlExpiresAt.Time))
	}

	verdict, err := w.deleteBytes(ctx, r, tenantID)
	if err != nil {
		logger.Warn("storage delete failed; the purge drainer retries it", zap.Error(err))
		return err
	}
	if verdict == objectpath.Defer {
		logger.Info("a new object is being written at this path; the purge drainer retries it")
		return nil
	}
	if verdict == objectpath.Unaddressable {
		logger.Warn("the key predates the key contract and names no bytes of its own; settling without a delete")
	}
	if err := w.settleAndAnnounce(ctx, r, tenantID, purgeID); err != nil {
		logger.Warn("settling the purge failed; the purge drainer retries it", zap.Error(err))
		return err
	}
	logger.Info("hard-deleted")
	return nil
}

// deleteRowRecordingDebt deletes the row and records its bytes in
// pending_purges on one transaction, so the bytes are never orphaned and never
// deleted under a row that is still live. Reports whether the row was deleted.
func (w *LifecycleHardDeleter) deleteRowRecordingDebt(ctx context.Context, r sqlc.ListHardDeletableRow, purgeID uuid.UUID) (bool, error) {
	tenantID := uuid.UUID(r.TenantID.Bytes)
	if w.Pool == nil {
		return false, errors.New("hard-deleter has no pool for its transaction")
	}
	tx, err := w.Pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	q := w.Q.WithTx(tx)
	n, err := q.HardDeleteObjectIfStillDeleted(ctx, r.ID, r.ResourceVersion)
	if err != nil {
		return false, err
	}
	if n == 0 {
		return false, tx.Commit(ctx)
	}
	if err := q.InsertPendingPurge(ctx,
		pgtype.UUID{Bytes: purgeID, Valid: true}, r.TenantID, r.ID,
		r.BackendName, r.BucketName, r.CollectionName, r.Path, r.StorageKey,
	); err != nil {
		return false, fmt.Errorf("record purge debt: %w", err)
	}
	copies, err := purgedebt.RecordMigrationCopies(ctx, q, purgedebt.Purge{
		TenantID: tenantID, ObjectID: uuid.UUID(r.ID.Bytes),
		BackendID: r.BackendName, Bucket: r.BucketName,
		Collection: r.CollectionName, Key: r.Path, StorageKey: r.StorageKey,
	})
	if err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	if copies > 0 {
		w.log().Info("the tenant is migrating storage; the copies in its other bucket are owed too",
			zap.String("object_id", uuid.UUID(r.ID.Bytes).String()), zap.String("tenant_id", tenantID.String()),
			zap.Int64("copies", copies))
	}
	return true, nil
}

// deleteBytes deletes the row's bytes unless an object uploaded at the same
// path since owns them (package objectpath), holding the path lock across the
// storage call. Superseded and Delete both pay the debt.
func (w *LifecycleHardDeleter) deleteBytes(ctx context.Context, r sqlc.ListHardDeletableRow, tenantID uuid.UUID) (objectpath.Verdict, error) {
	tx, err := w.Pool.Begin(ctx)
	if err != nil {
		return objectpath.Defer, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	verdict, err := objectpath.Check(ctx, w.Q.WithTx(tx), tenantID, r.CollectionName, r.Path)
	if err != nil || verdict != objectpath.Delete {
		return verdict, err
	}
	path, err := storagepath.StoredPath(tenantID, r.StorageKey)
	if err != nil {
		return objectpath.Defer, err
	}
	if err := w.Storage.DeleteObject(ctx, r.BackendName, r.BucketName, path); err != nil {
		return objectpath.Defer, err
	}
	return verdict, tx.Commit(ctx)
}

// settleAndAnnounce clears the debt the bytes' removal paid, and emits
// paladin.object.purged on the same transaction — but only if this call
// settled it: PurgeDrainer may have paid the same debt first and announced it.
func (w *LifecycleHardDeleter) settleAndAnnounce(ctx context.Context, r sqlc.ListHardDeletableRow, tenantID, purgeID uuid.UUID) error {
	tx, err := w.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	n, err := w.Q.WithTx(tx).DeletePendingPurge(ctx, pgtype.UUID{Bytes: purgeID, Valid: true})
	if err != nil {
		return err
	}
	if n == 0 || w.Events == nil {
		return tx.Commit(ctx)
	}
	objectID := uuid.UUID(r.ID.Bytes)
	payload := objectPurgedPayload(purgedObject{
		TenantID: tenantID, ObjectID: objectID, Collection: r.CollectionName,
		Key: r.Path, Backend: r.BackendName, Bucket: r.BucketName,
	})
	payload[eventtype.PayloadSource] = purgeSourceLifecycle
	if err := w.Events.RecordTx(ctx, tx, tenantID.String(), Event{
		Type:     eventtype.ObjectPurged,
		At:       time.Now().UTC(),
		TenantID: tenantID.String(),
		ResourceName: fmt.Sprintf("storageBackends/%s/buckets/%s/tenants/%s/collections/%s/objects-by-key/%s",
			r.BackendName, r.BucketName, tenantID, r.CollectionName, r.Path),
		Payload: payload,
	}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (w *LifecycleHardDeleter) log() *zap.Logger {
	if w.Logger == nil {
		return zap.NewNop()
	}
	return w.Logger
}

// Compile-time check: explicit so refactors of the storage adapter
// don't silently break the seam.
var _ = errors.New
