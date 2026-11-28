//go:build integration

package integration

import (
	"context"
	"slices"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
	"github.com/oleg-tkachuk/paladin/backend/tests/integration/pgharness"
)

// The bucket the replica fixtures replicate from, and a second one whose
// failures must stay out of every answer about the first.
const (
	replicaBackend     = "primary"
	replicaBucket      = "paladin-test"
	replicaOtherBucket = "paladin-test-other"
	// replicaBackoff puts a failed row off well past the test's end.
	replicaBackoff = time.Hour
	// replicaClaimLease and replicaClaimBatch are the claims the worker's
	// side of these tests takes.
	replicaClaimLease = time.Minute
	replicaClaimBatch = 100
)

// replicaRow is one object_replicas row as the tests read it back.
type replicaRow struct {
	generation int64
	attempts   int32
	lastError  string
	due        bool
	dueNow     bool
}

type replicaFixture struct {
	h          *pgharness.Harness
	tenantA    uuid.UUID
	tenantB    uuid.UUID
	bucketID   pgtype.UUID
	otherID    pgtype.UUID
	admin      *adapters.BucketReplicaRepoV2
	workerRepo *adapters.ReplicaRepo
}

func newReplicaFixture(t *testing.T) replicaFixture {
	t.Helper()
	h := pgharness.Setup(t)
	f := replicaFixture{
		h:          h,
		tenantA:    mustCreateTenant(t, h.PoolMigrate, "replica-a-"+uuid.New().String()[:8]),
		tenantB:    mustCreateTenant(t, h.PoolMigrate, "replica-b-"+uuid.New().String()[:8]),
		admin:      adapters.NewBucketReplicaRepoV2(sqlc.New(h.PoolApp)),
		workerRepo: adapters.NewReplicaRepo(sqlc.New(h.PoolMigrate)),
	}
	mustCreateCollection(t, h.PoolMigrate, f.tenantA, "docs")
	mustCreateCollection(t, h.PoolMigrate, f.tenantB, "docs")
	mustEnsureBindableBucket(t, h.PoolMigrate, f.tenantA, replicaBackend, replicaOtherBucket)
	f.bucketID = mustBucketID(t, h.PoolMigrate, replicaBucket)
	f.otherID = mustBucketID(t, h.PoolMigrate, replicaOtherBucket)
	return f
}

func mustBucketID(t *testing.T, pool *pgxpool.Pool, name string) pgtype.UUID {
	t.Helper()
	var id pgtype.UUID
	if err := pool.QueryRow(context.Background(), `SELECT b.id FROM buckets b
		JOIN storage_backends sb ON sb.id = b.backend_id WHERE sb.name = $1 AND b.name = $2`,
		replicaBackend, name).Scan(&id); err != nil {
		t.Fatalf("bucket %s: %v", name, err)
	}
	return id
}

// seed writes one replica location: failed (attempts and an error, due after
// the backoff), due (queued, never tried) or settled (nothing due).
func (f replicaFixture) seed(t *testing.T, bucket pgtype.UUID, tenant uuid.UUID, key, state string) {
	t.Helper()
	var attempts int
	var lastErr *string
	var next *time.Time
	switch state {
	case "failed":
		attempts, lastErr = 3, ptr("SlowDown: reduce your request rate")
		next = ptr(time.Now().Add(replicaBackoff))
	case "due":
		next = ptr(time.Now())
	case "settled":
	default:
		t.Fatalf("unknown state %q", state)
	}
	if _, err := f.h.PoolMigrate.Exec(context.Background(), `INSERT INTO object_replicas
		(source_bucket_id, tenant_id, collection_name, path, object_id, attempts, last_error, next_attempt_at)
		VALUES ($1, $2, 'docs', $3, $4, $5, $6, $7)`,
		bucket, tenant, key, uuid.New(), attempts, lastErr, next); err != nil {
		t.Fatalf("seed %s: %v", key, err)
	}
}

func ptr[T any](v T) *T { return &v }

func (f replicaFixture) row(t *testing.T, bucket pgtype.UUID, tenant uuid.UUID, key string) replicaRow {
	t.Helper()
	var r replicaRow
	if err := f.h.PoolMigrate.QueryRow(context.Background(), `SELECT generation, attempts, COALESCE(last_error, ''),
		next_attempt_at IS NOT NULL, COALESCE(next_attempt_at <= now(), FALSE)
		FROM object_replicas WHERE source_bucket_id = $1 AND tenant_id = $2 AND collection_name = 'docs' AND path = $3`,
		bucket, tenant, key).Scan(&r.generation, &r.attempts, &r.lastError, &r.due, &r.dueNow); err != nil {
		t.Fatalf("read %s: %v", key, err)
	}
	return r
}

func (f replicaFixture) list(t *testing.T, ctx context.Context, args admindomain.ListFailedReplicasArgs) ([]admindomain.FailedReplica, *admindomain.ReplicaLocation) {
	t.Helper()
	args.BackendID, args.BucketName = replicaBackend, replicaBucket
	page, next, err := f.admin.ListFailedReplicas(ctx, args)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	return page, next
}

func keysOf(page []admindomain.FailedReplica) []string {
	out := make([]string, 0, len(page))
	for _, r := range page {
		out = append(out, r.Key)
	}
	return out
}

// The listing, on the runtime pool under row-level security, holds the
// bucket's failed replicas only — not a row merely due, not one settled, not
// another bucket's — in tenant, collection and key order, a page at a time.
func TestListFailedReplicas_OnTheAppPool(t *testing.T) {
	f := newReplicaFixture(t)
	f.seed(t, f.bucketID, f.tenantA, "a1", "failed")
	f.seed(t, f.bucketID, f.tenantA, "a2", "failed")
	f.seed(t, f.bucketID, f.tenantA, "due", "due")
	f.seed(t, f.bucketID, f.tenantA, "settled", "settled")
	f.seed(t, f.bucketID, f.tenantB, "b1", "failed")
	f.seed(t, f.otherID, f.tenantA, "other", "failed")

	first, second := f.tenantA, f.tenantB
	firstKeys, secondKeys := []string{"a1", "a2"}, []string{"b1"}
	if second.String() < first.String() {
		first, second = second, first
		firstKeys, secondKeys = secondKeys, firstKeys
	}
	want := append(slices.Clone(firstKeys), secondKeys...)

	cross := auth.WithCrossTenantRead(context.Background())
	page, next := f.list(t, cross, admindomain.ListFailedReplicasArgs{})
	if !slices.Equal(keysOf(page), want) || next != nil {
		t.Fatalf("list = %v (next %v), want %v on one page", keysOf(page), next, want)
	}
	r := page[0]
	if r.TenantID != first || r.Collection != "docs" || r.Attempts != 3 || r.LastError == "" || r.InFlight ||
		!r.NextAttemptAt.After(time.Now()) || r.UpdatedAt.IsZero() {
		t.Fatalf("first replica = %+v", r)
	}

	// Two to a page: the token resumes after the last location.
	page, next = f.list(t, cross, admindomain.ListFailedReplicasArgs{PageSize: 2})
	if !slices.Equal(keysOf(page), want[:2]) || next == nil || next.Key != want[1] {
		t.Fatalf("page 1 = %v (next %v), want %v", keysOf(page), next, want[:2])
	}
	page, next = f.list(t, cross, admindomain.ListFailedReplicasArgs{PageSize: 2, After: next})
	if !slices.Equal(keysOf(page), want[2:]) || next != nil {
		t.Fatalf("page 2 = %v (next %v), want %v", keysOf(page), next, want[2:])
	}

	page, _ = f.list(t, cross, admindomain.ListFailedReplicasArgs{TenantID: &second})
	if !slices.Equal(keysOf(page), secondKeys) {
		t.Fatalf("narrowed to %s = %v, want %v", second, keysOf(page), secondKeys)
	}

	// Row-level security is what the cross-tenant read widens: as one tenant,
	// the other's failures are not there.
	page, _ = f.list(t, auth.WithActingTenant(context.Background(), f.tenantA), admindomain.ListFailedReplicasArgs{})
	if !slices.Equal(keysOf(page), []string{"a1", "a2"}) {
		t.Fatalf("as tenant A = %v, want only its own", keysOf(page))
	}
}

// A redrive, as each tenant on the runtime pool, makes exactly the bucket's
// failed replicas due now; it keeps their attempts and error, bumps their
// generation, leaves every other row as it was, and can be repeated.
func TestRedriveFailedReplicas_OnTheAppPool(t *testing.T) {
	f := newReplicaFixture(t)
	ctx := context.Background()
	f.seed(t, f.bucketID, f.tenantA, "a1", "failed")
	f.seed(t, f.bucketID, f.tenantA, "a2", "failed")
	f.seed(t, f.bucketID, f.tenantA, "due", "due")
	f.seed(t, f.bucketID, f.tenantA, "settled", "settled")
	f.seed(t, f.bucketID, f.tenantB, "b1", "failed")
	f.seed(t, f.otherID, f.tenantA, "other", "failed")
	before := map[string]replicaRow{
		"a1": f.row(t, f.bucketID, f.tenantA, "a1"), "due": f.row(t, f.bucketID, f.tenantA, "due"),
		"settled": f.row(t, f.bucketID, f.tenantA, "settled"), "other": f.row(t, f.otherID, f.tenantA, "other"),
	}

	tenants, err := f.admin.FailedReplicaTenants(auth.WithCrossTenantRead(ctx), replicaBackend, replicaBucket)
	if err != nil || len(tenants) != 2 || !slices.Contains(tenants, f.tenantA) || !slices.Contains(tenants, f.tenantB) {
		t.Fatalf("tenants = %v, %v; want A and B", tenants, err)
	}

	asA := auth.WithActingTenant(ctx, f.tenantA)
	// As A, B's failure is out of reach whatever the call names.
	if n, err := f.admin.RedriveFailedReplicas(asA, replicaBackend, replicaBucket, f.tenantB); err != nil || n != 0 {
		t.Fatalf("B's rows as A = %d, %v; want 0", n, err)
	}
	if got := f.row(t, f.bucketID, f.tenantB, "b1"); got.dueNow {
		t.Fatal("tenant A's redrive made tenant B's replica due")
	}
	for i := range 2 {
		n, err := f.admin.RedriveFailedReplicas(asA, replicaBackend, replicaBucket, f.tenantA)
		if err != nil || n != 2 {
			t.Fatalf("redrive %d as A = %d, %v; want 2", i, n, err)
		}
	}
	got := f.row(t, f.bucketID, f.tenantA, "a1")
	if !got.dueNow || got.attempts != before["a1"].attempts || got.lastError != before["a1"].lastError ||
		got.generation != before["a1"].generation+2 {
		t.Fatalf("redriven a1 = %+v, want due now with its attempts and error, two generations on from %+v", got, before["a1"])
	}
	for _, key := range []string{"due", "settled"} {
		if got := f.row(t, f.bucketID, f.tenantA, key); got != before[key] {
			t.Errorf("%s = %+v, want it untouched %+v", key, got, before[key])
		}
	}
	if got := f.row(t, f.otherID, f.tenantA, "other"); got != before["other"] {
		t.Errorf("another bucket's failure = %+v, want it untouched %+v", got, before["other"])
	}

	asB := auth.WithActingTenant(ctx, f.tenantB)
	loc := admindomain.ReplicaLocation{TenantID: f.tenantB, Collection: "docs", Key: "b1"}
	if n, err := f.admin.RedriveFailedReplica(asB, replicaBackend, replicaBucket, loc); err != nil || n != 1 {
		t.Fatalf("one replica = %d, %v; want 1", n, err)
	}
	if got := f.row(t, f.bucketID, f.tenantB, "b1"); !got.dueNow {
		t.Fatalf("b1 = %+v, want due now", got)
	}
	for _, other := range []admindomain.ReplicaLocation{
		{TenantID: f.tenantA, Collection: "docs", Key: "due"},
		{TenantID: f.tenantA, Collection: "docs", Key: "settled"},
		{TenantID: f.tenantA, Collection: "docs", Key: "nope"},
	} {
		if n, err := f.admin.RedriveFailedReplica(asA, replicaBackend, replicaBucket, other); err != nil || n != 0 {
			t.Errorf("%s, not failed = %d, %v; want 0", other.Key, n, err)
		}
	}
	if n, err := f.admin.RedriveFailedReplica(asA, replicaBackend, replicaOtherBucket,
		admindomain.ReplicaLocation{TenantID: f.tenantA, Collection: "docs", Key: "a2"}); err != nil || n != 0 {
		t.Errorf("a key of this bucket named in another = %d, %v; want 0", n, err)
	}
}

// A redrive of a replica a worker holds the claim on is not lost to that
// claim's outcome: a failure at the old generation does not put it off again,
// a copy or a forget at the old generation leaves it due, and the listing
// says it is in flight while claimed.
func TestRedriveSurvivesTheWorkersClaim(t *testing.T) {
	ctx := context.Background()
	for _, outcome := range []string{"retry", "copy", "forget"} {
		t.Run(outcome, func(t *testing.T) {
			f := newReplicaFixture(t)
			asA := auth.WithActingTenant(ctx, f.tenantA)
			f.seed(t, f.bucketID, f.tenantA, "k", "failed")
			// The backoff ran out, and a worker claimed the row.
			if _, err := f.h.PoolMigrate.Exec(ctx, `UPDATE object_replicas SET next_attempt_at = now() - interval '1 second'
				WHERE source_bucket_id = $1`, f.bucketID); err != nil {
				t.Fatal(err)
			}
			claims, err := f.workerRepo.ClaimReplicas(ctx, f.bucketID, replicaClaimBatch, replicaClaimLease)
			if err != nil || len(claims) != 1 {
				t.Fatalf("claim = %v, %v", claims, err)
			}
			page, _ := f.list(t, auth.WithCrossTenantRead(ctx), admindomain.ListFailedReplicasArgs{})
			if len(page) != 1 || !page[0].InFlight {
				t.Fatalf("claimed = %+v, want it in flight", page)
			}

			if n, err := f.admin.RedriveFailedReplica(asA, replicaBackend, replicaBucket,
				admindomain.ReplicaLocation{TenantID: f.tenantA, Collection: "docs", Key: "k"}); err != nil || n != 1 {
				t.Fatalf("redrive = %d, %v; want 1", n, err)
			}
			c := claims[0]
			switch outcome {
			case "retry":
				err = f.workerRepo.RetryReplica(ctx, c, replicaBackoff, "still failing")
			case "copy":
				err = f.workerRepo.RecordReplicaCopy(ctx, c, worker.ReplicaCopy{
					BucketID: f.otherID, ObjectID: c.ObjectID, WrittenAt: time.Now(), SizeBytes: 1,
				})
			case "forget":
				err = f.workerRepo.ForgetReplica(ctx, c)
			}
			if err != nil {
				t.Fatalf("%s: %v", outcome, err)
			}
			got := f.row(t, f.bucketID, f.tenantA, "k")
			if !got.dueNow {
				t.Fatalf("after the claim's %s: %+v, want the redrive to hold — due now", outcome, got)
			}
			again, err := f.workerRepo.ClaimReplicas(ctx, f.bucketID, replicaClaimBatch, replicaClaimLease)
			if err != nil || len(again) != 1 || again[0].Generation != c.Generation+1 {
				t.Fatalf("next claim = %+v, %v; want the row at the redrive's generation", again, err)
			}
		})
	}
}
