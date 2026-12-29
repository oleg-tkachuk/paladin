package worker

import (
	"context"
	"fmt"
	"maps"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/eventtype"
	"github.com/oleg-tkachuk/paladin/backend/internal/logger"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
)

// UploadAnnouncement is what a producer of paladin.object.uploaded knows of
// the upload beyond the object's row.
type UploadAnnouncement struct {
	ObjectID uuid.UUID
	// Actor is the subject the upload is made for; "" for a worker's own.
	Actor string
	// Extra is added to the payload: where the bytes came from, when that is
	// not a client's upload.
	Extra map[string]any
}

// AnnounceUploaded is a promote's onPromoted that records
// paladin.object.uploaded on the promote's transaction, so the event commits
// with the change or not at all (ADR-0003). It reports the object as the
// promote left it, read on that transaction, under its canonical name
// (ADR-0014). nil when events is nil: nothing is announced.
func AnnounceUploaded(events EventProducer, a UploadAnnouncement) func(ctx context.Context, tx pgx.Tx) error {
	if events == nil {
		return nil
	}
	return func(ctx context.Context, tx pgx.Tx) error {
		log := logger.FromContext(ctx).With(zap.String("object_id", a.ObjectID.String()))
		row, err := sqlc.New(tx).GetUploadedObject(ctx, pgtype.UUID{Bytes: a.ObjectID, Valid: true})
		if err != nil {
			log.Error("failed to read the object to announce its upload; the change is rolled back", zap.Error(err))
			return fmt.Errorf("read uploaded object %s: %w", a.ObjectID, err)
		}
		tenant := uuid.UUID(row.TenantID.Bytes).String()
		payload := map[string]any{
			eventtype.PayloadTenantID:    tenant,
			eventtype.PayloadCollection:  row.CollectionName,
			eventtype.PayloadKey:         row.Path,
			eventtype.PayloadObjectID:    a.ObjectID.String(),
			eventtype.PayloadContentType: row.ContentType,
		}
		if row.SizeBytes != nil {
			payload[eventtype.PayloadSizeBytes] = *row.SizeBytes
		}
		if row.Etag != nil {
			payload[eventtype.PayloadETag] = *row.Etag
		}
		maps.Copy(payload, a.Extra)
		if err := events.RecordTx(ctx, tx, tenant, Event{
			Type:     eventtype.ObjectUploaded,
			At:       time.Now().UTC(),
			TenantID: tenant,
			ResourceName: fmt.Sprintf(objectResourceNameFormat,
				row.BackendName, row.BucketName, tenant, row.CollectionName, row.Path),
			ActorSubject: a.Actor,
			Payload:      payload,
		}); err != nil {
			log.Error("failed to record the object's upload event; the change is rolled back", zap.Error(err))
			return fmt.Errorf("record the upload event of object %s: %w", a.ObjectID, err)
		}
		log.Debug("recorded the object's upload event")
		return nil
	}
}
