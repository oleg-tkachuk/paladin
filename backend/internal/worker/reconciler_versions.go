package worker

import (
	"context"
	"errors"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/bucketgate"
	"github.com/oleg-tkachuk/paladin/backend/internal/safecast"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
)

// VersionProbe HEADs a PENDING version's bytes under its own key (ADR-0054).
// Satisfied by *adapters.ReconcilerProbe; a StorageProbe without it leaves
// PENDING versions to their clients and the storage events.
type VersionProbe interface {
	HeadVersion(ctx context.Context, versionID uuid.UUID) (etag string, sizeBytes int64, checksum, sequencer string, placed statemachine.Placement, found bool, err error)
}

// versionSettler is the slice of *statemachine.Transitioner that settles an
// expired PENDING version.
type versionSettler interface {
	PromoteVersionInTx(ctx context.Context, versionID uuid.UUID, placed *statemachine.Placement, etag string, sizeBytes int64, checksum, sequencer string, source statemachine.Source, onPromoted func(ctx context.Context, tx pgx.Tx) error) (statemachine.VersionPromotion, error)
	DiscardExpiredVersion(ctx context.Context, versionID uuid.UUID, grace time.Duration, reason statemachine.FailureReason) (bool, error)
}

// reconcileVersions settles the PENDING versions whose upload URL expired
// by the pending grace, as reconcile settles a PENDING object: bytes found
// where the URL was signed are promoted and made current, announced as an
// object's upload is; none, or bytes that cannot be promoted, discard the
// version, whose key is owed to the purge drainer (migration 155). It
// returns the first failure.
func (r *ReconcilerV2) reconcileVersions(ctx context.Context) (first error) {
	probe, ok := r.probe.(VersionProbe)
	if !ok {
		return nil
	}
	gate := newBucketDeferrals(r.log, bucketgate.Read)
	_, err := claimAdmitted(ctx, gate, safecast.Int32(r.cfg.BatchSize),
		func(limit int32, deferred []pgtype.UUID) ([]statemachine.ExpiredVersion, error) {
			return r.sm.ScanExpiredVersions(ctx, r.cfg.PendingGraceTTL, int(limit), deferred)
		},
		func(v statemachine.ExpiredVersion) bucketGateRow {
			return bucketGateRow{
				ID: v.BucketID, BackendName: v.BackendName, BucketName: v.BucketName,
				Enabled: v.Enabled, ReadOnly: v.ReadOnly, ProvisionState: v.ProvisionState,
			}
		},
		func(v statemachine.ExpiredVersion) error {
			keepFirst(&first, r.reconcileVersion(ctx, r.sm, probe, v))
			return nil
		})
	if err != nil {
		keepFirst(&first, tickCutShort(ctx, r.log, "failed to scan expired object versions", err))
	}
	return first
}

// reconcileVersion settles one expired PENDING version.
func (r *ReconcilerV2) reconcileVersion(ctx context.Context, sm versionSettler, probe VersionProbe, v statemachine.ExpiredVersion) error {
	log := r.log.With(zap.String("object_id", v.ObjectID.String()), zap.String("version_id", v.VersionID.String()))
	etag, size, checksum, seq, placed, found, err := probe.HeadVersion(ctx, v.VersionID)
	if err != nil {
		log.Warn("failed to HEAD the object version", zap.Error(err))
		return err
	}
	reason := statemachine.FailedPresignExpired
	if found {
		promoted, err := sm.PromoteVersionInTx(ctx, v.VersionID, &placed, etag, size, checksum, seq,
			statemachine.SourceReconciler, r.announceUploaded(v.ObjectID))
		switch {
		case err == nil:
			log.Info("promoted an expired object version whose bytes were uploaded",
				zap.Bool("changed", promoted.Changed), zap.Bool("replaced", promoted.Replaced != nil))
			return nil
		case errors.Is(err, statemachine.ErrContentMismatch):
			reason = statemachine.FailedContentMismatch
		case errors.Is(err, statemachine.ErrObjectNotAvailable),
			errors.Is(err, statemachine.ErrVersionPlacement),
			errors.Is(err, statemachine.ErrNotAnchored),
			errors.Is(err, statemachine.ErrVersionLocked):
			log.Info("the expired object version's bytes cannot be promoted; discarding it", zap.Error(err))
		default:
			log.Warn("failed to promote the object version", zap.Error(err))
			return err
		}
	}
	discarded, err := sm.DiscardExpiredVersion(ctx, v.VersionID, r.cfg.PendingGraceTTL, reason)
	if err != nil {
		log.Warn("failed to discard the object version", zap.Error(err))
		return err
	}
	if !discarded {
		log.Info("object version changed since the scan (promoted, or gone); keeping it")
	}
	return nil
}
