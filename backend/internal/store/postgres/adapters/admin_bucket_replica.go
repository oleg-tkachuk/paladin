package adapters

import (
	"context"
	"fmt"
	"uuid"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	"github.com/oleg-tkachuk/paladin/backend/internal/filter/cel"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
)

// BucketReplicaRepoV2 is a bucket's failed replicas as the admin API reads
// and redrives them (object_replicas, ADR-0050), over the admin plane's
// row-level-security pool: the caller scopes each call — a cross-tenant read
// to list, the acting tenant to redrive. The worker's own view of the same
// rows is ReplicaRepo, on its cross-tenant pool.
type BucketReplicaRepoV2 struct {
	q *sqlc.Queries
}

// NewBucketReplicaRepoV2 returns the repository over q.
func NewBucketReplicaRepoV2(q *sqlc.Queries) *BucketReplicaRepoV2 {
	return &BucketReplicaRepoV2{q: q}
}

var _ admindomain.BucketReplicaRepository = (*BucketReplicaRepoV2)(nil)

// The FailedReplicaSchema fields ListFailedReplicas bounds.
const (
	failedReplicaAttemptsField    = "attempts"
	failedReplicaUpdatedAtField   = "updated_at"
	failedReplicaNextAttemptField = "next_attempt_at"
)

// failedReplicaHints are the bounds a filter puts on ListFailedReplicas,
// as its query takes them. A disjunction narrows nothing: the listing is one
// query, not one per branch.
type failedReplicaHints struct {
	attemptsGTE, attemptsLTE       *int64
	updatedGTE, updatedLTE         pgtype.Timestamptz
	nextAttemptGTE, nextAttemptLTE pgtype.Timestamptz
}

func failedReplicaHintsOf(pd cel.Pushdown) failedReplicaHints {
	var h failedReplicaHints
	h.attemptsGTE, h.attemptsLTE = pd.IntHint(failedReplicaAttemptsField)
	h.updatedGTE, h.updatedLTE = timeBounds(pd, failedReplicaUpdatedAtField)
	h.nextAttemptGTE, h.nextAttemptLTE = timeBounds(pd, failedReplicaNextAttemptField)
	return h
}

// ListFailedReplicas returns one page of the bucket's failed replicas, and
// the last location when the page is full.
func (r *BucketReplicaRepoV2) ListFailedReplicas(
	ctx context.Context, args admindomain.ListFailedReplicasArgs,
) ([]admindomain.FailedReplica, *admindomain.ReplicaLocation, error) {
	pageSize := pageSizeOrDefault(args.PageSize)
	var tenant, afterTenant pgtype.UUID
	if args.TenantID != nil {
		tenant = pgUUID(*args.TenantID)
	}
	var afterCollection, afterKey string
	if args.After != nil {
		afterTenant = pgUUID(args.After.TenantID)
		afterCollection, afterKey = args.After.Collection, args.After.Key
	}
	h := failedReplicaHintsOf(hints(cel.FailedReplicaSchema, args.Filter))
	rows, err := r.q.ListFailedReplicas(ctx, args.BackendID, args.BucketName, tenant,
		afterTenant, afterCollection, afterKey,
		h.attemptsGTE, h.attemptsLTE, h.updatedGTE, h.updatedLTE, h.nextAttemptGTE, h.nextAttemptLTE,
		pageSize)
	if err != nil {
		return nil, nil, fmt.Errorf("list failed replicas: %w", err)
	}
	out := make([]admindomain.FailedReplica, 0, len(rows))
	for _, row := range rows {
		out = append(out, admindomain.FailedReplica{
			ReplicaLocation: admindomain.ReplicaLocation{
				TenantID: uuidFrom(row.TenantID), Collection: row.CollectionName, Key: row.Path,
			},
			Attempts:      row.Attempts,
			LastError:     derefStr(row.LastError),
			NextAttemptAt: timeFrom(row.NextAttemptAt),
			UpdatedAt:     timeFrom(row.UpdatedAt),
			InFlight:      row.InFlight,
		})
	}
	if len(out) < int(pageSize) {
		return out, nil, nil
	}
	last := out[len(out)-1].ReplicaLocation
	return out, &last, nil
}

// FailedReplicaTenants returns the tenants with a failed replica in the
// bucket, in id order.
func (r *BucketReplicaRepoV2) FailedReplicaTenants(ctx context.Context, backendID, bucketName string) ([]uuid.UUID, error) {
	rows, err := r.q.FailedReplicaTenants(ctx, backendID, bucketName)
	if err != nil {
		return nil, fmt.Errorf("list the tenants with failed replicas: %w", err)
	}
	out := make([]uuid.UUID, 0, len(rows))
	for _, id := range rows {
		out = append(out, uuidFrom(id))
	}
	return out, nil
}

// RedriveFailedReplicas makes the tenant's failed replicas in the bucket due
// now.
func (r *BucketReplicaRepoV2) RedriveFailedReplicas(ctx context.Context, backendID, bucketName string, tenantID uuid.UUID) (int64, error) {
	n, err := r.q.RedriveFailedReplicas(ctx, backendID, bucketName, pgUUID(tenantID))
	if err != nil {
		return 0, fmt.Errorf("redrive failed replicas: %w", err)
	}
	return n, nil
}

// RedriveFailedReplica makes the replica at loc due now if it is failed.
func (r *BucketReplicaRepoV2) RedriveFailedReplica(
	ctx context.Context, backendID, bucketName string, loc admindomain.ReplicaLocation,
) (int64, error) {
	n, err := r.q.RedriveFailedReplica(ctx, backendID, bucketName, pgUUID(loc.TenantID), loc.Collection, loc.Key)
	if err != nil {
		return 0, fmt.Errorf("redrive a failed replica: %w", err)
	}
	return n, nil
}
