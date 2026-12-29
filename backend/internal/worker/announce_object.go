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

// ObjectAnnouncement is what a producer of an object event knows of the
// change beyond the object's row.
type ObjectAnnouncement struct {
	ObjectID uuid.UUID
	// Actor is the subject the change is made for; "" for a worker's own.
	Actor string
	// Extra is added to the payload: what the event says of the change
	// itself, such as where a copy's bytes came from.
	Extra map[string]any
}

// AnnounceUploaded is a promote's onPromoted that records
// paladin.object.uploaded, with the bytes the promote recorded, as
// AnnounceObject records an event.
func AnnounceUploaded(events EventProducer, a ObjectAnnouncement) func(ctx context.Context, tx pgx.Tx) error {
	return announceObject(events, eventtype.ObjectUploaded, a, func(row sqlc.GetUploadedObjectRow, payload map[string]any) {
		payload[eventtype.PayloadContentType] = row.ContentType
		if row.SizeBytes != nil {
			payload[eventtype.PayloadSizeBytes] = *row.SizeBytes
		}
		if row.Etag != nil {
			payload[eventtype.PayloadETag] = *row.Etag
		}
	})
}

// AnnounceObject is a state change's callback that records an event of type
// typ about the object on the change's transaction, so the event commits
// with the change or not at all (ADR-0003). It names the object as the change
// left it, read on that transaction, canonically (ADR-0014). nil when events
// is nil: nothing is announced.
func AnnounceObject(events EventProducer, typ string, a ObjectAnnouncement) func(ctx context.Context, tx pgx.Tx) error {
	return announceObject(events, typ, a, nil)
}

// announceObject is AnnounceObject with describe adding to the payload what
// the event reports of the row.
func announceObject(events EventProducer, typ string, a ObjectAnnouncement, describe func(row sqlc.GetUploadedObjectRow, payload map[string]any)) func(ctx context.Context, tx pgx.Tx) error {
	if events == nil {
		return nil
	}
	return func(ctx context.Context, tx pgx.Tx) error {
		log := logger.FromContext(ctx).With(zap.String("object_id", a.ObjectID.String()), zap.String("event_type", typ))
		row, err := sqlc.New(tx).GetUploadedObject(ctx, pgtype.UUID{Bytes: a.ObjectID, Valid: true})
		if err != nil {
			log.Error("failed to read the object to announce its change; the change is rolled back", zap.Error(err))
			return fmt.Errorf("read object %s for its %s event: %w", a.ObjectID, typ, err)
		}
		tenant := uuid.UUID(row.TenantID.Bytes).String()
		payload := map[string]any{
			eventtype.PayloadTenantID:   tenant,
			eventtype.PayloadCollection: row.CollectionName,
			eventtype.PayloadKey:        row.Path,
			eventtype.PayloadObjectID:   a.ObjectID.String(),
		}
		if describe != nil {
			describe(row, payload)
		}
		maps.Copy(payload, a.Extra)
		if err := events.RecordTx(ctx, tx, tenant, Event{
			Type:     typ,
			At:       time.Now().UTC(),
			TenantID: tenant,
			ResourceName: fmt.Sprintf(objectResourceNameFormat,
				row.BackendName, row.BucketName, tenant, row.CollectionName, row.Path),
			ActorSubject: a.Actor,
			Payload:      payload,
		}); err != nil {
			log.Error("failed to record the object's event; the change is rolled back", zap.Error(err))
			return fmt.Errorf("record the %s event of object %s: %w", typ, a.ObjectID, err)
		}
		log.Debug("recorded the object's event")
		return nil
	}
}
