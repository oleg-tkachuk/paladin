//go:build integration

package components

import (
	"context"
	"errors"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	"github.com/oleg-tkachuk/paladin/backend/internal/storage/s3adapter"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
)

// bucketDeleteWait is how long the reconciler gets to delete the bucket.
const bucketDeleteWait = 30 * time.Second

// notEmptyProvisioner refuses to delete a bucket that still holds key, as S3
// does. SeaweedFS deletes a bucket with its contents by default, and with that
// off counts the folders of deleted keys as contents for minutes.
type notEmptyProvisioner struct {
	*s3adapter.ProvisionerRouter
	holds func() bool
}

func (p notEmptyProvisioner) DeleteBucket(ctx context.Context, backendID, bucketName string) error {
	if p.holds() {
		return errors.New("api error BucketNotEmpty: the bucket still holds an owed key")
	}
	return p.ProvisionerRouter.DeleteBucket(ctx, backendID, bucketName)
}

// A bucket deleted on the backend soon after its objects still holds their
// older versions' bytes and whatever a live upload URL wrote since: debts that
// hold no delete of it (migrations 139 and 155). The store refuses such a
// bucket as not empty and the purge drainer pays nothing in one being deleted,
// so it used to stay in 'deletion_failed' for good.
func TestDeletingABucketOnTheBackendTakesTheKeysItOwes(t *testing.T) {
	t.Parallel()
	v := seedVersionedFixture(t)
	provisioner := s3adapter.NewProvisionerRouter(v.store.registry)

	first := uploadThrough(t, v.ctx, v.h, v.f, []byte("the older version"))
	second := uploadThrough(t, v.ctx, v.h, v.f, []byte("the current version"))
	older := objectVersions(t, v.ctx, v.pool, first.Object.ObjectID)[0].storageKey
	current := v.versionKey(t, second.VersionID)

	// The object's own debt is paid; what is left holds no delete.
	mustExec(t, v.ctx, v.pool, `DELETE FROM objects WHERE id = $1`, first.Object.ObjectID)
	if err := v.store.objects.DeleteObject(v.ctx, v.f.backend, v.f.bucket, mustStoredPath(t, v.f, current)); err != nil {
		t.Fatalf("delete the current version's bytes: %v", err)
	}
	if v.debts(t, older) == 0 {
		t.Fatal("the delete owes nothing for the older version")
	}
	if v.store.etag(t, v.ctx, mustStoredPath(t, v.f, older)) == "" {
		t.Fatal("the older version's bytes are gone before the bucket's delete")
	}
	mustExec(t, v.ctx, v.pool, `DELETE FROM collections WHERE tenant_id = $1 AND name = $2`, v.f.tenantID, v.f.collection)

	store := notEmptyProvisioner{ProvisionerRouter: provisioner, holds: func() bool {
		return v.store.etag(t, v.ctx, mustStoredPath(t, v.f, older)) != ""
	}}
	repo := adapters.NewBucketRepoV2(sqlc.New(v.pool), v.pool)
	refs, err := repo.CountBucketReferences(v.ctx, v.f.backend, v.f.bucket, false)
	if err != nil {
		t.Fatalf("count references: %v", err)
	}
	for _, ref := range refs {
		if ref.Count != 0 {
			t.Fatalf("%d %s hold the bucket, want nothing to", ref.Count, ref.Relation)
		}
	}
	if err := repo.MarkDeleting(v.ctx, v.f.backend, v.f.bucket, 0); err != nil {
		t.Fatalf("mark deleting: %v", err)
	}

	ctx, stop := context.WithTimeout(v.ctx, bucketDeleteWait)
	defer stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = worker.NewBucketReconciler(repo, store, v.store.objects,
			worker.BucketReconcilerConfig{Interval: time.Hour}, zap.NewNop()).Run(ctx)
	}()
	for {
		b, err := repo.Get(ctx, v.f.backend, v.f.bucket)
		if errors.Is(err, admindomain.ErrNotFound) {
			break
		}
		if err != nil {
			t.Fatalf("read the bucket: %v", err)
		}
		if b.ProvisionState == admindomain.BucketProvisionStateDeletionFailed {
			t.Fatal("the bucket is stuck in deletion_failed")
		}
		time.Sleep(50 * time.Millisecond)
	}
	stop()
	<-done

	if exists, err := provisioner.BucketExists(v.ctx, v.f.backend, v.f.bucket); err != nil || exists {
		t.Errorf("the backend still has the bucket: %v, %v", exists, err)
	}
	if n := v.debts(t, older); n != 0 {
		t.Errorf("debts for the older version = %d after the bucket went, want 0", n)
	}
}

// A delete of the registration alone leaves the backend's bucket to the
// operator, so the older versions' bytes Paladin still owes hold it, as an
// object's own do: with the row gone nothing would ever delete them. What a
// live upload URL may still write does not hold it.
func TestDeletingABucketsRowIsHeldByTheVersionBytesItOwes(t *testing.T) {
	t.Parallel()
	v := seedVersionedFixture(t)
	first := uploadThrough(t, v.ctx, v.h, v.f, []byte("the older version"))
	uploadThrough(t, v.ctx, v.h, v.f, []byte("a newer version"))
	uploadThrough(t, v.ctx, v.h, v.f, []byte("the current version"))
	// Not the first: a version recorded from the object row has no URL expiry.
	older := objectVersions(t, v.ctx, v.pool, first.Object.ObjectID)[1].storageKey
	mustExec(t, v.ctx, v.pool, `DELETE FROM objects WHERE id = $1`, first.Object.ObjectID)
	unboundFixture(t, v.ctx, v.pool, v.f)

	if n := pendingPurgeRefs(t, v.ctx, v.pool, v.f); n != 2 {
		t.Errorf("DeleteBucket counts %d debts holding the bucket, want the 2 older versions' bytes", n)
	}
	// The admin plane's session sees no other tenant's debts.
	deleteRow := func() (err error) {
		admin := uuid.New()
		asRole(t, v.ctx, v.pool, appRole, &admin, func(tx pgx.Tx) {
			err = pgx.BeginFunc(v.ctx, tx, func(tx pgx.Tx) error {
				return adapters.NewBucketRepoV2(sqlc.New(v.pool), v.pool).DeleteTx(v.ctx, tx, v.f.backend, v.f.bucket, 0)
			})
		})
		return err
	}
	if err := deleteRow(); !errors.Is(err, admindomain.ErrConflict) {
		t.Fatalf("delete the row while the older version's bytes are owed = %v, want ErrConflict", err)
	}

	// The drainer pays the bytes after the grace, not after the URL's expiry.
	mustExec(t, v.ctx, v.pool, `UPDATE pending_purges SET writable_until = writable_until - $1::interval`, (2 * urlKeySettleGrace).String())
	if err := urlKeyDrainer(v.pool, v.store.objects).Sweep(v.ctx); err != nil {
		t.Fatalf("drain: %v", err)
	}
	if v.store.etag(t, v.ctx, mustStoredPath(t, v.f, older)) != "" {
		t.Error("the older version's bytes are still in the bucket")
	}
	if n := v.debts(t, older); n != 1 {
		t.Errorf("debts for the older version = %d, want 1: its upload URL is still live", n)
	}
	if err := deleteRow(); err != nil {
		t.Errorf("delete the row once the bytes are gone: %v", err)
	}
}

// The drainer pays nothing in a bucket being deleted, so there the debts hold
// nothing: dropping the registration is the way out of deletion_failed.
func TestDeletingABucketsRowAfterAFailedDeletionTakesItsVersionDebts(t *testing.T) {
	t.Parallel()
	v := seedVersionedFixture(t)
	first := uploadThrough(t, v.ctx, v.h, v.f, []byte("the older version"))
	uploadThrough(t, v.ctx, v.h, v.f, []byte("the current version"))
	mustExec(t, v.ctx, v.pool, `DELETE FROM objects WHERE id = $1`, first.Object.ObjectID)
	unboundFixture(t, v.ctx, v.pool, v.f)
	mustExec(t, v.ctx, v.pool, `UPDATE buckets SET provision_state = 'deletion_failed' WHERE name = $1`, v.f.bucket)

	if n := pendingPurgeRefs(t, v.ctx, v.pool, v.f); n != 0 {
		t.Errorf("DeleteBucket counts %d debts holding the bucket, want 0", n)
	}

	if err := adapters.NewBucketRepoV2(sqlc.New(v.pool), v.pool).Delete(v.ctx, v.f.backend, v.f.bucket, 0); err != nil {
		t.Fatalf("delete the row: %v", err)
	}
}
