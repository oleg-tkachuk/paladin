package eventingest

import (
	"context"
	"errors"
	"fmt"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
)

// promoteVersion handles an uploaded event at a bucket path no object row
// records: the bytes of a new version of an object, written under the
// version's own key (ADR-0054), are found by that key, and the promote makes
// the version current with paladin.object.uploaded on its transaction, as an
// object's first promote does. A path no PENDING version records either is
// skipped, as it was before versions had keys.
func (h *PromoteHandler) promoteVersion(ctx context.Context, logger *zap.Logger, ev CloudEvent, tenant pgtype.UUID, tenantID uuid.UUID) error {
	f := ev.SubjectFields
	if f.StoragePath == "" || h.Versions == nil || h.VersionPromoter == nil {
		return nil
	}
	path := f.StoragePath
	row, err := h.Versions.LookupPendingVersionByStorageKey(ctx, tenant, &path)
	if errors.Is(err, pgx.ErrNoRows) {
		logger.Debug("no pending version at the event's path either; skipping",
			zap.String("tenant_id", f.TenantID), zap.String("storage_path", path))
		return nil
	}
	if err != nil {
		return fmt.Errorf("lookup pending version: %w", err)
	}
	versionID, objectID := uuid.UUID(row.VersionID.Bytes), uuid.UUID(row.ObjectID.Bytes)
	logger = logger.With(zap.String("object_id", objectID.String()), zap.String("version_id", versionID.String()))
	placed, ok := versionWrittenThroughURL(logger, ev, row)
	if !ok {
		return nil
	}
	collection, key := row.CollectionName, row.ObjectPath
	resourceName := h.objectResourceName(ctx, f.TenantID, collection, key)
	promoted, err := h.VersionPromoter.PromoteVersionInTx(ctx, versionID, placed,
		f.Etag, f.SizeBytes, "", f.Sequencer, statemachine.SourceEvent,
		func(ctx context.Context, tx pgx.Tx) error {
			return h.emitUploaded(ctx, tx, ev, resourceName, collection, key, objectID)
		})
	switch {
	case errors.Is(err, statemachine.ErrContentMismatch),
		errors.Is(err, statemachine.ErrObjectNotAvailable),
		errors.Is(err, statemachine.ErrVersionPlacement),
		errors.Is(err, statemachine.ErrVersionLocked):
		// Retrying cannot change it, and an event alone is no grounds to
		// discard: the version stays PENDING, and the reconciler HEADs it
		// once its URL has expired and settles it from the store's answer.
		logger.Warn("event's version cannot be promoted; leaving it for the reconciler", zap.Error(err))
		return nil
	case errors.Is(err, statemachine.ErrNotAnchored):
		logger.Info("promote refused: the event's bucket is not the one the version's upload is anchored to; skipping", zap.Error(err))
		return nil
	case err != nil:
		return fmt.Errorf("promote version: %w", err)
	}
	logger.Info("version promote outcome",
		zap.Bool("changed", promoted.Changed), zap.Bool("replaced", promoted.Replaced != nil))
	if promoted.Changed {
		h.record(ctx, logger, ev, actionObjectUploaded, resourceName, tenantID, objectID)
	}
	return nil
}

// versionWrittenThroughURL is writtenThroughURL for a version: an event from
// the bucket its URL is signed for is the version's; one from any other is
// skipped. An event naming no bucket is taken to be from the anchor.
func versionWrittenThroughURL(logger *zap.Logger, ev CloudEvent, row sqlc.LookupPendingVersionByStorageKeyRow) (*statemachine.Placement, bool) {
	if ev.SubjectFields.Bucket == "" {
		return nil, true
	}
	if ev.SubjectFields.Bucket != row.AnchorBucketName {
		logger.Warn("uploaded event from a bucket the version's upload is not anchored to; skipping",
			zap.String("event_bucket", ev.SubjectFields.Bucket),
			zap.String("anchor_bucket", row.AnchorBucketName))
		return nil, false
	}
	return &statemachine.Placement{BackendID: row.AnchorBackendName, Bucket: row.AnchorBucketName}, true
}
