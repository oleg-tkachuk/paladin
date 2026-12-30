package adapters

import (
	"context"
	"errors"
	"fmt"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/bucketgate"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
)

// LifecycleSource implements worker.BucketLifecycleSource.
type LifecycleSource struct {
	q *sqlc.Queries
}

func NewLifecycleSource(q *sqlc.Queries) *LifecycleSource { return &LifecycleSource{q: q} }

var (
	_ worker.BucketLifecycleSource = (*LifecycleSource)(nil)
	_ worker.ReplicationSource     = (*LifecycleSource)(nil)
)

func (s *LifecycleSource) ListBucketsWithLifecycle(ctx context.Context) ([]worker.LifecycleBucket, error) {
	rows, err := s.q.ListBucketsWithLifecycle(ctx)
	if err != nil {
		return nil, fmt.Errorf("list buckets-with-lifecycle: %w", err)
	}
	out := make([]worker.LifecycleBucket, 0, len(rows))
	for _, row := range rows {
		out = append(out, worker.LifecycleBucket{
			ID: row.BucketID,
			State: bucketgate.State{
				Enabled: row.Enabled, ReadOnly: row.ReadOnly, ProvisionState: row.ProvisionState,
			},
			Bucket: decodeBucketRow(
				row.BackendName, row.BucketName, row.DisplayName, row.Region, row.Labels,
				row.OwnerTenantID, row.CedarPolicy, row.Constraints, row.LifecycleRules,
				row.ObjectLockEnabled, lockModeFromSQL(row.ObjectLockDefaultMode), row.ObjectLockDefaultRetentionSeconds,
				row.VersioningEnabled, row.VersioningKeepDeletesForever,
				row.ReplicationEnabled, row.ReplicationDestination, row.ReplicationFilter,
				row.ProvisionState, row.PublicRead, row.PublicBaseUrl, row.CreatedOnBackend,
				row.ResourceVersion, row.CreatedAt, row.UpdatedAt,
			),
		})
	}
	return out, nil
}

func (s *LifecycleSource) ListCollectionBindings(ctx context.Context, backendID, bucketName string) ([]worker.CollectionBinding, error) {
	rows, err := s.q.ListCollectionBindingsForBucket(ctx, backendID, bucketName)
	if err != nil {
		return nil, fmt.Errorf("list collection bindings: %w", err)
	}
	out := make([]worker.CollectionBinding, 0, len(rows))
	for _, row := range rows {
		out = append(out, worker.CollectionBinding{
			TenantID:   uuidFrom(row.TenantID),
			Collection: row.CollectionName,
		})
	}
	return out, nil
}

// ListBucketsWithReplication satisfies worker.ReplicationSource. Same shape
// as ListBucketsWithLifecycle — different filter predicate — with the state
// the bucket gate decides the source's read on.
func (s *LifecycleSource) ListBucketsWithReplication(ctx context.Context) ([]worker.ReplicationBucket, error) {
	rows, err := s.q.ListBucketsWithReplication(ctx)
	if err != nil {
		return nil, fmt.Errorf("list buckets-with-replication: %w", err)
	}
	out := make([]worker.ReplicationBucket, 0, len(rows))
	for _, row := range rows {
		out = append(out, worker.ReplicationBucket{
			ID: row.BucketID,
			State: bucketgate.State{
				Enabled: row.Enabled, ReadOnly: row.ReadOnly, ProvisionState: row.ProvisionState,
			},
			Bucket: decodeBucketRow(
				row.BackendName, row.BucketName, row.DisplayName, row.Region, row.Labels,
				row.OwnerTenantID, row.CedarPolicy, row.Constraints, row.LifecycleRules,
				row.ObjectLockEnabled, lockModeFromSQL(row.ObjectLockDefaultMode), row.ObjectLockDefaultRetentionSeconds,
				row.VersioningEnabled, row.VersioningKeepDeletesForever,
				row.ReplicationEnabled, row.ReplicationDestination, row.ReplicationFilter,
				row.ProvisionState, row.PublicRead, row.PublicBaseUrl, row.CreatedOnBackend,
				row.ResourceVersion, row.CreatedAt, row.UpdatedAt,
			),
		})
	}
	return out, nil
}

// BucketGateState reads one bucket's gate state by backend and bucket name,
// for the replication worker's write to its destination.
func (s *LifecycleSource) BucketGateState(ctx context.Context, backendID, bucketName string) (worker.BucketGateState, error) {
	row, err := s.q.GetBucketGateState(ctx, backendID, bucketName)
	if errors.Is(err, pgx.ErrNoRows) {
		return worker.BucketGateState{}, fmt.Errorf("%w: %s/%s", worker.ErrReplicationDestinationUnknown, backendID, bucketName)
	}
	if err != nil {
		return worker.BucketGateState{}, fmt.Errorf("read bucket gate state: %w", err)
	}
	return worker.BucketGateState{
		ID:    row.BucketID,
		State: bucketgate.State{Enabled: row.Enabled, ReadOnly: row.ReadOnly, ProvisionState: row.ProvisionState},
	}, nil
}

// ObjectReplicationState re-reads one object's state and version for the
// replication worker. A row that is gone answers Found false, not an error.
func (s *LifecycleSource) ObjectReplicationState(ctx context.Context, tenantID, objectID uuid.UUID) (worker.ReplicationObjectState, error) {
	row, err := s.q.GetObjectReplicationState(ctx, pgUUID(tenantID), pgUUID(objectID))
	if errors.Is(err, pgx.ErrNoRows) {
		return worker.ReplicationObjectState{}, nil
	}
	if err != nil {
		return worker.ReplicationObjectState{}, fmt.Errorf("read object state: %w", err)
	}
	return worker.ReplicationObjectState{
		Found: true, State: string(row.State), ResourceVersion: row.ResourceVersion,
	}, nil
}

// LifecycleObjectIter implements worker.LifecycleObjectIter via paginated
// reads. Uses object_id-descending cursor so each page is a fresh, point-in-
// time slice of newer-than-last objects (UUIDv7 monotonicity).
type LifecycleObjectIter struct {
	q        *sqlc.Queries
	pageSize int32
}

func NewLifecycleObjectIter(q *sqlc.Queries) *LifecycleObjectIter {
	return &LifecycleObjectIter{q: q, pageSize: 200}
}

var _ worker.LifecycleObjectIter = (*LifecycleObjectIter)(nil)

func (it *LifecycleObjectIter) IterateObjects(ctx context.Context, tenantID uuid.UUID, collection string, cb func(worker.LifecycleObjectRow) error) error {
	var afterID pgtype.UUID
	for {
		rows, err := it.q.IterateObjectsForLifecycle(ctx, pgUUID(tenantID), collection, afterID, it.pageSize)
		if err != nil {
			return fmt.Errorf("iterate objects: %w", err)
		}
		if len(rows) == 0 {
			return nil
		}
		for _, row := range rows {
			var size int64
			if row.SizeBytes != nil {
				size = *row.SizeBytes
			}
			err := cb(worker.LifecycleObjectRow{
				ObjectID:        uuidFrom(row.ID),
				Key:             row.Path,
				State:           string(row.State),
				ContentType:     row.ContentType,
				SizeBytes:       size,
				Metadata:        decodeMap(row.Metadata),
				Tags:            decodeMap(row.Tags),
				CreatedAt:       timeFrom(row.CreatedAt),
				UpdatedAt:       timeFrom(row.UpdatedAt),
				CommittedAt:     timePtr(row.CommittedAt),
				ExternalRef:     derefStr(row.ExternalRef),
				ResourceVersion: row.ResourceVersion,
				Locked:          row.Locked,
			})
			if err != nil {
				return err
			}
		}
		// Advance cursor to the oldest object_id in this page.
		last := rows[len(rows)-1]
		afterID = last.ID
		// Short page → no more rows.
		if len(rows) < int(it.pageSize) {
			return nil
		}
	}
}

var _ worker.ExpirableVersionSource = (*LifecycleObjectIter)(nil)

// IterateExpirableVersions pages through the versions a noncurrent
// expiration may delete under (tenant, collection), newest object first.
func (it *LifecycleObjectIter) IterateExpirableVersions(ctx context.Context, tenantID uuid.UUID, collection string, cutoff time.Time, keepNewest uint32, cb func(worker.ExpirableVersion) error) error {
	var afterObject, afterVersion pgtype.UUID
	for {
		rows, err := it.q.ListExpirableNoncurrentVersions(ctx, int64(keepNewest), pgtype.Timestamptz{Time: cutoff, Valid: true},
			pgUUID(tenantID), collection, afterObject, afterVersion, it.pageSize)
		if err != nil {
			return fmt.Errorf("list expirable versions: %w", err)
		}
		for _, row := range rows {
			var size, versionSize int64
			if row.SizeBytes != nil {
				size = *row.SizeBytes
			}
			if row.VersionSizeBytes != nil {
				versionSize = *row.VersionSizeBytes
			}
			err := cb(worker.ExpirableVersion{
				Object: worker.LifecycleObjectRow{
					ObjectID:        uuidFrom(row.ID),
					Key:             row.Path,
					State:           string(row.State),
					ContentType:     row.ContentType,
					SizeBytes:       size,
					Metadata:        decodeMap(row.Metadata),
					Tags:            decodeMap(row.Tags),
					CreatedAt:       timeFrom(row.CreatedAt),
					UpdatedAt:       timeFrom(row.UpdatedAt),
					CommittedAt:     timePtr(row.CommittedAt),
					ExternalRef:     derefStr(row.ExternalRef),
					ResourceVersion: row.ResourceVersion,
				},
				VersionID: uuidFrom(row.VersionID),
				SizeBytes: versionSize,
			})
			if err != nil {
				return err
			}
		}
		if len(rows) < int(it.pageSize) {
			return nil
		}
		last := rows[len(rows)-1]
		afterObject, afterVersion = last.ID, last.VersionID
	}
}
