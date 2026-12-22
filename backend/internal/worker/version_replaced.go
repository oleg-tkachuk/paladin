package worker

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/eventtype"
	"github.com/oleg-tkachuk/paladin/backend/internal/logger"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/purgedebt"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
)

// VersionDeleteSourceUpload is the source the version_deleted event of a
// replacing upload names (ADR-0054, stage 5c), telling it apart from
// DeleteObjectVersion's and a lifecycle expiry's.
const VersionDeleteSourceUpload = "upload"

// AnnounceReplacedVersion is the statemachine.ReplacedHook every process
// that promotes versions sets (the data plane, the ingest plane, the
// reconciler): on the promote's transaction, it owes the copies a storage
// migration in flight made of the replaced version's key, as a version's
// delete does, and records paladin.object.version_deleted with source
// upload. events may be nil: the copies are owed and nothing is announced.
func AnnounceReplacedVersion(events EventProducer) statemachine.ReplacedHook {
	return func(ctx context.Context, tx pgx.Tx, r statemachine.ReplacedVersion) error {
		log := logger.FromContext(ctx).With(
			zap.String("object_id", r.ObjectID.String()), zap.String("version_id", r.VersionID.String()))
		q := sqlc.New(tx)
		copies, err := purgedebt.RecordMigrationCopies(ctx, q, purgedebt.Purge{TenantID: r.TenantID, ObjectID: r.ObjectID})
		if err != nil {
			log.Error("failed to owe the migration's copies of a replaced version; the promote is rolled back", zap.Error(err))
			return err
		}
		if copies > 0 {
			log.Info("the tenant is migrating storage; the copies of the replaced version are owed too", zap.Int64("copies", copies))
		}
		if events == nil {
			log.Info("version replaced by an upload; no event producer to announce it")
			return nil
		}
		row, err := q.GetUploadedObject(ctx, pgtype.UUID{Bytes: r.ObjectID, Valid: true})
		if err != nil {
			log.Error("failed to read the object to announce its replaced version; the promote is rolled back", zap.Error(err))
			return fmt.Errorf("read the object of replaced version %s: %w", r.VersionID, err)
		}
		tenant := r.TenantID.String()
		if err := events.RecordTx(ctx, tx, tenant, Event{
			Type:     eventtype.ObjectVersionDeleted,
			At:       time.Now().UTC(),
			TenantID: tenant,
			ResourceName: fmt.Sprintf(objectResourceNameFormat,
				row.BackendName, row.BucketName, tenant, row.CollectionName, row.Path),
			Payload: map[string]any{
				eventtype.PayloadTenantID:   tenant,
				eventtype.PayloadCollection: row.CollectionName,
				eventtype.PayloadKey:        row.Path,
				eventtype.PayloadObjectID:   r.ObjectID.String(),
				eventtype.PayloadVersionID:  r.VersionID.String(),
				eventtype.PayloadSource:     VersionDeleteSourceUpload,
			},
		}); err != nil {
			log.Error("failed to record the replaced version's event; the promote is rolled back", zap.Error(err))
			return err
		}
		log.Info("version replaced by an upload; its delete is announced")
		return nil
	}
}
