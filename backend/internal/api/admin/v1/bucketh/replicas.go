package bucketh

import (
	"context"
	"errors"
	"fmt"
	"uuid"

	"connectrpc.com/connect/v2"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/apiutil"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/clienttext"
	celpkg "github.com/oleg-tkachuk/paladin/backend/internal/filter/cel"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
	"github.com/oleg-tkachuk/paladin/backend/internal/rpcerr"
	commonv1 "github.com/oleg-tkachuk/paladin/sdk/go/gen/paladin/common/v1"
)

// Failed replicas (ADR-0050): a replica location whose last attempt failed
// and that is still due waits out a backoff of up to six hours. An operator
// who fixed the cause reads them here and redrives them — makes them due now.
//
// Reading them is reading the bucket, and redriving them is configuring its
// replication, both for the bucket's admins only: the list names every
// tenant's keys, and the error text is the storage backend's, unredacted, as
// the dispatcher's delivery errors and a bucket's provision error are.

// SetReplicas attaches the failed-replica repository.
func (h *Handler) SetReplicas(r admindomain.BucketReplicaRepository) { h.replicas = r }

// Log keys of the replica operations.
const (
	logReplicaTenant     = "replica_tenant_id"
	logReplicaCollection = "replica_collection"
	logReplicaKey        = "replica_key"
	logRedriven          = "redriven"
	logListed            = "listed"
)

// ListFailedReplicas returns one page of the bucket's failed replicas that
// match filter (CEL over FailedReplicaSchema), and where the next page starts.
// The filter narrows the page the store read; the cursor is the store's, so a
// page the filter emptied still leads to the next.
func (h *Handler) ListFailedReplicas(
	ctx context.Context, args admindomain.ListFailedReplicasArgs, filter string,
) ([]admindomain.FailedReplica, *admindomain.ReplicaLocation, error) {
	if _, err := h.replicaGate(ctx, opListFailedReplicas, args.BackendID, args.BucketName, cedar.ActionReadBucket); err != nil {
		return nil, nil, err
	}
	// The rows are every tenant's; the gate above is what licenses the read.
	args.Filter = filter
	page, next, err := h.replicas.ListFailedReplicas(auth.WithCrossTenantRead(ctx), args)
	if err != nil {
		return nil, nil, h.answer(opListFailedReplicas, args.BackendID, args.BucketName, err)
	}
	for i := range page {
		page[i].LastError = clienttext.Printable(page[i].LastError)
	}
	page, err = celpkg.FilterPage(h.cel, celpkg.FailedReplicaSchema, filter, page, failedReplicaRow)
	if err != nil {
		return nil, nil, h.answer(opListFailedReplicas, args.BackendID, args.BucketName,
			rpcerr.New(connect.CodeInvalidArgument, fmt.Errorf("filter: %w", err)))
	}
	h.log.Debug("failed replicas listed",
		zap.String("op", opListFailedReplicas), zap.String("backend_id", args.BackendID),
		zap.String("bucket_name", args.BucketName), zap.Int(logListed, len(page)), zap.String("actor", grantedBy(ctx)))
	return page, next, nil
}

// failedReplicaRow projects a failed replica onto FailedReplicaSchema.
func failedReplicaRow(r admindomain.FailedReplica) map[string]any {
	return map[string]any{
		"tenant_id":       r.TenantID.String(),
		"collection":      r.Collection,
		"key":             r.Key,
		"attempts":        int64(r.Attempts),
		"last_error":      r.LastError,
		"next_attempt_at": r.NextAttemptAt,
		"updated_at":      r.UpdatedAt,
		"in_flight":       r.InFlight,
	}
}

// RedriveReplica makes the replica at loc due now, if it is failed, and
// returns 1; one that is not failed is left alone and returns 0. The write
// acts as the replica's tenant, which row-level security admits it for.
func (h *Handler) RedriveReplica(ctx context.Context, backendID, bucketName string, loc admindomain.ReplicaLocation) (int64, error) {
	stored, err := h.redriveGate(ctx, opRedriveReplica, backendID, bucketName)
	if err != nil {
		return 0, err
	}
	if loc.TenantID == uuid.Nil() || loc.Collection == "" || loc.Key == "" {
		return 0, h.answer(opRedriveReplica, backendID, bucketName, connect.NewError(connect.CodeInvalidArgument,
			"a replica is named by its tenant, collection and key"))
	}
	n, err := h.replicas.RedriveFailedReplica(auth.WithActingTenant(ctx, loc.TenantID), backendID, bucketName, loc)
	if err != nil {
		return 0, h.answer(opRedriveReplica, backendID, bucketName, err)
	}
	h.redriven(ctx, opRedriveReplica, stored, n,
		zap.String(logReplicaTenant, loc.TenantID.String()),
		zap.String(logReplicaCollection, loc.Collection), zap.String(logReplicaKey, loc.Key))
	return n, nil
}

// RedriveFailedReplicas makes every failed replica of the bucket due now and
// returns how many. Row-level security admits a write for one tenant at a
// time, so the tenants with failures are read across tenants and each one's
// rows redriven as it. A failure part-way leaves the tenants before it
// redriven; a retry redrives the rest, and the ones already due again.
func (h *Handler) RedriveFailedReplicas(ctx context.Context, backendID, bucketName string) (int64, error) {
	stored, err := h.redriveGate(ctx, opRedriveReplicas, backendID, bucketName)
	if err != nil {
		return 0, err
	}
	tenants, err := h.replicas.FailedReplicaTenants(auth.WithCrossTenantRead(ctx), backendID, bucketName)
	if err != nil {
		return 0, h.answer(opRedriveReplicas, backendID, bucketName, err)
	}
	var total int64
	for _, tenant := range tenants {
		n, err := h.replicas.RedriveFailedReplicas(auth.WithActingTenant(ctx, tenant), backendID, bucketName, tenant)
		if err != nil {
			h.log.Warn("failed replicas redriven in part before a failure",
				zap.String("op", opRedriveReplicas), zap.String("backend_id", backendID),
				zap.String("bucket_name", bucketName), zap.Int64(logRedriven, total),
				zap.String(logReplicaTenant, tenant.String()))
			return 0, h.answer(opRedriveReplicas, backendID, bucketName, err)
		}
		total += n
	}
	h.redriven(ctx, opRedriveReplicas, stored, total)
	return total, nil
}

// replicaGate gates replica operation op: a platform or bucket admin, the
// repository wired, and action on the bucket as stored. It returns the
// stored bucket.
func (h *Handler) replicaGate(ctx context.Context, op, backendID, bucketName string, action cedar.Action) (admindomain.Bucket, error) {
	if err := apiutil.RequireAnyRole(ctx, manageRoles...); err != nil {
		return admindomain.Bucket{}, err
	}
	if h.replicas == nil {
		return admindomain.Bucket{}, h.answer(op, backendID, bucketName,
			connect.NewError(connect.CodeUnavailable, "bucket replicas not wired"))
	}
	return h.authorizeStored(ctx, op, action, backendID, bucketName)
}

// errRedriveNotReplicating refuses a redrive the worker would not act on: it
// claims no row of a bucket with replication off or naming no destination.
var errRedriveNotReplicating = errors.New(
	"the bucket does not replicate: enable replication with a destination before redriving its replicas")

// redriveGate gates redrive op: replicaGate with ConfigureReplication, then
// a bucket that replicates, so the worker tries what the redrive makes due.
func (h *Handler) redriveGate(ctx context.Context, op, backendID, bucketName string) (admindomain.Bucket, error) {
	stored, err := h.replicaGate(ctx, op, backendID, bucketName, cedar.ActionConfigureReplication)
	if err != nil {
		return admindomain.Bucket{}, err
	}
	if !stored.Replication.Enabled || stored.Replication.DestinationBucket == "" {
		return admindomain.Bucket{}, h.answer(op, backendID, bucketName,
			rpcerr.WithReason(connect.NewError(connect.CodeFailedPrecondition, errRedriveNotReplicating.Error()), commonv1.ErrorReason_ERROR_REASON_FAILED_PRECONDITION).WithCause(errRedriveNotReplicating))
	}
	return stored, nil
}

// redriven logs that op made n of bucket b's failed replicas due, and who
// asked.
func (h *Handler) redriven(ctx context.Context, op string, b admindomain.Bucket, n int64, extra ...zap.Field) {
	h.log.Info("failed replicas redriven", append([]zap.Field{
		zap.String("op", op),
		zap.String("tenant_id", b.OwnerTenantID.String()),
		zap.String("backend_id", b.BackendID),
		zap.String("bucket_name", b.BucketName),
		zap.Int64(logRedriven, n),
		zap.String("actor", grantedBy(ctx)),
	}, extra...)...)
}
