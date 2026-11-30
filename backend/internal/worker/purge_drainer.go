package worker

import (
	"context"
	"errors"
	"fmt"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/bucketgate"
	"github.com/oleg-tkachuk/paladin/backend/internal/eventtype"
	"github.com/oleg-tkachuk/paladin/backend/internal/storage/storagepath"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/objectpath"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
)

// PurgeDrainer reclaims bytes whose database row is already gone.
//
// The permanent-delete path deletes the objects row first and the S3 bytes
// second — deliberately, because the reverse ordering could delete a live
// object's bytes and then fail to remove its row. The residue of the safe
// ordering is bytes with no row, and until this worker existed that residue
// was unrecoverable: nothing in the schema remembered where those bytes were,
// so the only way to find one was to list the bucket.
//
// The handler now writes a pending_purges row in the same transaction that
// deletes the object, then attempts the byte-delete itself. This drains
// whatever that attempt could not finish. It is the retry half of a
// transactional outbox over bytes (ADR-0003), and it is the component that
// emits paladin.object.purged — the event that means the bytes are actually gone,
// as distinct from paladin.object.deleted, which only means the row changed state.
//
// It also drains the debts a delete leaves for the key an upload URL of the
// deleted row may still write (pending_purges.writable_until, migration 139):
// due only once that URL is past its expiry by WriteSettleGrace, decided by the
// rows of the path in the URL's bucket, and announcing nothing.
//
// Idempotent throughout: S3 DELETE on an absent key succeeds, so re-issuing a
// delete that already landed is free. That is what makes "leave the debt row
// on any doubt" the correct failure policy.
type PurgeDrainer struct {
	Pool    *pgxpool.Pool
	Q       *sqlc.Queries
	Storage StorageDeleter
	// Events is optional. Without it the bytes are still reclaimed and the
	// debt still settles — only paladin.object.purged is skipped, which keeps a
	// deployment with no subscriptions from needing a dispatcher here.
	Events    EventProducer
	Interval  time.Duration
	BatchSize int32
	// MaxBackoff caps the retry curve. Debt is never dropped: a row that
	// keeps failing keeps being retried at this cadence, because the
	// alternative — discarding it — is silently leaking the bytes again,
	// which is the bug this worker exists to fix.
	MaxBackoff time.Duration
	// WriteSettleGrace is how long past its expiry a deleted row's upload URL
	// may still be landing a PUT the store accepted before it
	// (worker.jobs.reconciler.write_settle_grace): the debt for the key that
	// URL could write is claimed only after it.
	WriteSettleGrace time.Duration
	Logger           *zap.Logger
}

// Run blocks until ctx is cancelled. Disabled when Interval <= 0, which leaves
// every debt unpaid: a failed byte-delete, and the key of every deleted object
// whose upload URL could write it — a discarded upload's included — which also
// keeps its bucket from being deleted. Nothing else pays them.
func (w *PurgeDrainer) Run(ctx context.Context) error {
	if w.Interval <= 0 {
		return nil
	}
	if w.BatchSize <= 0 {
		w.BatchSize = 100
	}
	if w.MaxBackoff <= 0 {
		w.MaxBackoff = time.Hour
	}
	return RunTicker(ctx, "purge_drainer", w.Interval, func(ctx context.Context) error {
		return w.Sweep(ctx)
	})
}

// Sweep drains one batch of due debt.
//
// Exported so a test can drive a single tick without the ticker.
//
// The claim runs in its own transaction with FOR UPDATE SKIP LOCKED, so
// concurrent worker replicas split the backlog rather than racing for the same
// rows. The storage calls happen INSIDE that transaction's lifetime on
// purpose: holding the row lock for the duration is what stops a second
// replica from issuing a duplicate delete while this one is mid-flight. The
// batch is small and the lock is per-row, so the contention cost is bounded.
//
// Debt is claimed only from the buckets the bucket gate admits as a write of
// bytes (bucket_gate.go): a draining or disabled backend keeps its debt, due
// and untouched, until it takes deletes again. Deleting bytes is a write of
// bytes, refused there as DeleteObject with permanent is: a drain moves what
// the backend holds, and whatever copies it relies on a source that does not
// change under the copy.
//
// It returns the first failure of the tick: one that rolled the tick back, or
// a debt whose bytes could not be deleted and was rescheduled. A debt deferred
// because an upload holds its path, or because the gate refuses its bucket, is
// not a failure.
func (w *PurgeDrainer) Sweep(ctx context.Context) error {
	tx, err := w.Pool.Begin(ctx)
	if err != nil {
		w.log().Warn("purge drainer: begin", zap.Error(err))
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	q := w.Q.WithTx(tx)
	gate := newBucketDeferrals(w.log(), bucketgate.BytesWrite)
	// A row whose settlement must not stand aborts the whole tick.
	//
	// drainOne used to return nothing, and its `return` on a failed
	// announcement exited drainOne — not Sweep — so the commit below ran
	// anyway and persisted the DeletePendingPurge that had already executed
	// in this transaction. The debt settled, the event was never emitted, and
	// the row was gone, so no later tick could retry it. The comment there
	// said the tick rolls back; nothing did.
	var failed error
	_, err = claimAdmitted(ctx, gate, w.BatchSize,
		func(limit int32, deferred []pgtype.UUID) ([]sqlc.ListDuePurgesRow, error) {
			return q.ListDuePurges(ctx, limit, w.settleGrace(), deferred)
		},
		purgeBucket,
		func(r sqlc.ListDuePurgesRow) error { return w.drainOne(ctx, tx, r, &failed) })
	if err != nil {
		// The deferred Rollback does the work. Every settlement in this tick
		// is discarded, including ones that succeeded — which is the trade
		// the emit branch already chose: an unannounced purge is worse than a
		// repeated one, and the repeat is free because the storage DELETE is
		// idempotent.
		keepFirst(&failed, tickCutShort(ctx, w.log(), "purge drainer: tick rolled back", err))
		return failed
	}
	if err := tx.Commit(ctx); err != nil {
		// Nothing is lost: uncommitted settlements mean the debt rows stay,
		// and the next tick re-issues storage deletes that are idempotent.
		w.log().Warn("purge drainer: commit", zap.Error(err))
		keepFirst(&failed, err)
	}
	return failed
}

// purgeBucket is the bucket a claimed debt is owed on.
func purgeBucket(r sqlc.ListDuePurgesRow) bucketGateRow {
	return bucketGateRow{
		ID: r.BucketID, BackendName: r.BackendName, BucketName: r.BucketName,
		Enabled: r.Enabled, ReadOnly: r.ReadOnly, ProvisionState: r.ProvisionState,
	}
}

// drainOne reclaims one object's bytes and settles its debt.
//
// Order is bytes-then-bookkeeping, which is safe here for the same reason it
// is safe in LifecycleHardDeleter and NOT safe in the API handler: there is no
// live row to strand. The row this debt describes was deleted before the debt
// was ever written.
// drainOne reclaims one object's bytes and settles its debt.
//
// A non-nil error means THIS TICK MUST NOT COMMIT: the row's settlement is
// already written to the transaction and standing it up without the
// announcement is the failure the emit branch exists to prevent. A storage
// failure is not one of those — it records attempts and last_error, which are
// writes that MUST survive, so it returns nil and keeps the failure in failed
// instead, for the tick to report.
func (w *PurgeDrainer) drainOne(ctx context.Context, tx pgx.Tx, r sqlc.ListDuePurgesRow, failed *error) error {
	purgeID := uuid.UUID(r.ID.Bytes)
	tenantID := uuid.UUID(r.TenantID.Bytes)
	logger := w.log().With(
		zap.String("purge_id", purgeID.String()),
		zap.String("tenant_id", tenantID.String()),
		zap.String("bucket", r.BucketName),
		zap.String("path", r.Path),
		zap.Int32("attempts", r.Attempts),
	)

	uploadURLKey := r.WritableUntil.Valid
	if uploadURLKey {
		logger = logger.With(zap.Time("url_expired_at", r.WritableUntil.Time))
	}
	verdict, err := w.check(ctx, tx, tenantID, r)
	if err != nil {
		// A failed statement aborts the transaction; nothing in this tick
		// can commit.
		logger.Warn("purge drainer: path check failed", zap.Error(err))
		return err
	}
	if verdict == objectpath.Defer {
		// Deferred, not failed: the upload owns the path for now.
		keepFirst(failed, w.reschedule(ctx, tx, r, logger, errPathInUse))
		return nil
	}
	if verdict == objectpath.Unaddressable {
		logger.Warn("purge drainer: the key predates the key contract and names no bytes of its own; settling without a delete",
			zap.String("collection", r.CollectionName))
	}
	if verdict == objectpath.Delete {
		if err := w.deleteBytes(ctx, tenantID, r); err != nil {
			keepFirst(failed, err)
			keepFirst(failed, w.reschedule(ctx, tx, r, logger, err))
			return nil
		}
	}

	// Settle and announce on the same tx. paladin.object.purged is emitted ONLY
	// here and on the equivalent path in LifecycleHardDeleter — never on a
	// state transition — so a consumer that sees it can rely on the bytes
	// being gone. A superseded debt counts: the new object's write replaced
	// them.
	if _, err := w.Q.WithTx(tx).DeletePendingPurge(ctx, r.ID); err != nil {
		logger.Warn("purge drainer: settle failed", zap.Error(err))
		return err
	}
	if r.MigrationCopy {
		// A storage migration's copy in its other bucket (package
		// purgedebt): the object's own debt announces the purge, once.
		logger.Info("purged a storage migration's copy", zap.Bool("superseded", verdict == objectpath.Superseded))
		return nil
	}
	if uploadURLKey {
		// The key a deleted row's upload URL could write (migration 139):
		// bytes no row recorded, not the object's own, whose debt announces
		// its purge.
		logUploadURLKeySettled(logger, verdict)
		return nil
	}
	if err := w.emitPurged(ctx, tx, tenantID, r); err != nil {
		// Roll the whole tick back rather than settle silently: an
		// unannounced purge is worse than a repeated one, and the repeat is
		// free (idempotent DELETE).
		logger.Warn("purge drainer: emit paladin.object.purged failed", zap.Error(err))
		return err
	}
	logger.Info("purged", zap.Bool("superseded", verdict == objectpath.Superseded))
	return nil
}

// deleteBytes deletes the bytes at the path r records (ADR-0052).
func (w *PurgeDrainer) deleteBytes(ctx context.Context, tenantID uuid.UUID, r sqlc.ListDuePurgesRow) error {
	path, err := storagepath.StoredPath(tenantID, r.StorageKey)
	if err != nil {
		return err
	}
	return w.Storage.DeleteObject(ctx, r.BackendName, r.BucketName, path)
}

// check decides r under the path lock. The debt for the key a deleted row's
// upload URL could write names that URL's bucket, and only a row owning the
// path in that bucket owns the bytes there (objectpath.CheckIn); every other
// debt follows the object's own bytes (objectpath.Check).
func (w *PurgeDrainer) check(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, r sqlc.ListDuePurgesRow) (objectpath.Verdict, error) {
	q := w.Q.WithTx(tx)
	if r.WritableUntil.Valid {
		return objectpath.CheckIn(ctx, q, tenantID, r.CollectionName, r.Path, r.BucketID)
	}
	return objectpath.Check(ctx, q, tenantID, r.CollectionName, r.Path)
}

// logUploadURLKeySettled logs how the debt for the key a deleted row's upload
// URL could write was settled, once that URL had expired.
func logUploadURLKeySettled(logger *zap.Logger, verdict objectpath.Verdict) {
	switch verdict {
	case objectpath.Superseded:
		logger.Info("a deleted object's upload URL has expired; a newer object owns its key in this bucket, so its bytes are kept")
	case objectpath.Delete:
		logger.Info("a deleted object's upload URL has expired; deleted whatever it wrote under the key")
	}
}

// settleGrace is WriteSettleGrace as the interval the claim compares with.
func (w *PurgeDrainer) settleGrace() pgtype.Interval {
	return pgtype.Interval{Microseconds: w.WriteSettleGrace.Microseconds(), Valid: true}
}

// errPathInUse is recorded on a debt deferred because an upload holds its path.
var errPathInUse = errors.New("a new object is being written at this path; retrying later")

// reschedule records a failed or deferred attempt and pushes the debt out by
// the backoff. It returns the write's own failure, for the tick to report; it
// never aborts the tick: the attempts/last_error write MUST survive, and
// nothing was settled for this row, so the tick may still commit.
func (w *PurgeDrainer) reschedule(ctx context.Context, tx pgx.Tx, r sqlc.ListDuePurgesRow, logger *zap.Logger, cause error) error {
	backoff := w.backoffFor(r.Attempts)
	if err := w.Q.WithTx(tx).ReschedulePendingPurge(ctx, r.ID, ptrTo(cause.Error()),
		pgtype.Interval{Microseconds: backoff.Microseconds(), Valid: true}); err != nil {
		logger.Warn("purge drainer: reschedule failed", zap.Error(err))
		return err
	}
	logger.Warn("purge drainer: bytes not deleted; will retry",
		zap.Duration("retry_in", backoff), zap.Error(cause))
	return nil
}

// emitPurged enqueues paladin.object.purged on the caller's tx. Shape mirrors
// paladin.tenant.purged, the existing precedent for "the thing is really gone".
func (w *PurgeDrainer) emitPurged(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, r sqlc.ListDuePurgesRow) error {
	if w.Events == nil {
		return nil
	}
	objectID := uuid.UUID(r.ObjectID.Bytes)
	err := w.Events.RecordTx(ctx, tx, tenantID.String(), Event{
		Type:     eventtype.ObjectPurged,
		At:       time.Now().UTC(),
		TenantID: tenantID.String(),
		ResourceName: fmt.Sprintf("storageBackends/%s/buckets/%s/tenants/%s/collections/%s/objects-by-key/%s",
			r.BackendName, r.BucketName, tenantID, r.CollectionName, r.Path),
		Payload: objectPurgedPayload(purgedObject{
			TenantID: tenantID, ObjectID: objectID, Collection: r.CollectionName,
			Key: r.Path, Backend: r.BackendName, Bucket: r.BucketName,
		}),
	})
	return err
}

// backoffFor doubles per attempt from one minute, capped at MaxBackoff. Slow
// on purpose: a persistent failure here is a backend or credential problem an
// operator has to fix, and hammering it every tick only fills the log.
func (w *PurgeDrainer) backoffFor(attempts int32) time.Duration {
	d := time.Minute
	for i := int32(0); i < attempts && d < w.MaxBackoff; i++ {
		d *= 2
	}
	if d > w.MaxBackoff {
		d = w.MaxBackoff
	}
	return d
}

func (w *PurgeDrainer) log() *zap.Logger {
	if w.Logger == nil {
		return zap.NewNop()
	}
	return w.Logger
}

func ptrTo[T any](v T) *T { return &v }
