package admindomain

import (
	"context"
	"time"
	"uuid"
)

// ReplicaLocation is where a replicated object is, and where its replica
// lands in the destination bucket (ADR-0050): the same tenant, collection and
// key. It is also the order a bucket's failed replicas are listed in.
type ReplicaLocation struct {
	TenantID   uuid.UUID
	Collection string
	Key        string
}

// FailedReplica is a replica location whose last attempt failed and that is
// still due: attempts > 0 with a next attempt scheduled. Every failure the
// worker records sets the attempts, the error and the next attempt together;
// a success, a settle or a new write clears them.
type FailedReplica struct {
	ReplicaLocation
	Attempts      int32
	LastError     string
	NextAttemptAt time.Time
	UpdatedAt     time.Time
	// InFlight is a row a worker holds the claim on now.
	InFlight bool
}

// ListFailedReplicasArgs narrows and pages a bucket's failed replicas.
type ListFailedReplicasArgs struct {
	BackendID  string
	BucketName string
	// TenantID narrows the listing to one tenant's objects; nil lists all.
	TenantID *uuid.UUID
	// After is the last location of the previous page; nil is the first.
	After    *ReplicaLocation
	PageSize int32
	// Filter is the caller's CEL over FailedReplicaSchema. The store narrows
	// by the part SQL can express; the handler still judges every row.
	Filter string
}

// BucketReplicaRepository reads and redrives a bucket's failed replicas.
// Its rows are under row-level security: a listing asks across tenants, a
// redrive acts as the one tenant whose rows it writes.
type BucketReplicaRepository interface {
	// ListFailedReplicas returns one page and the location the next starts
	// after; nil when this page is the last.
	ListFailedReplicas(ctx context.Context, args ListFailedReplicasArgs) ([]FailedReplica, *ReplicaLocation, error)
	// FailedReplicaTenants returns the tenants with a failed replica in the
	// bucket.
	FailedReplicaTenants(ctx context.Context, backendID, bucketName string) ([]uuid.UUID, error)
	// RedriveFailedReplicas makes one tenant's failed replicas in the bucket
	// due now and returns how many.
	RedriveFailedReplicas(ctx context.Context, backendID, bucketName string, tenantID uuid.UUID) (int64, error)
	// RedriveFailedReplica makes the replica at loc due now if it is failed,
	// and returns 1, or 0 when it is not.
	RedriveFailedReplica(ctx context.Context, backendID, bucketName string, loc ReplicaLocation) (int64, error)
}
