//go:build integration

package components

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
	"github.com/oleg-tkachuk/paladin/backend/internal/storage/s3adapter"
	"github.com/oleg-tkachuk/paladin/backend/internal/storage/storagepath"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
	"github.com/oleg-tkachuk/paladin/backend/tests/objectrow"
)

// The reconciler HEADs a PENDING upload's bytes without a lock, so a client
// may regenerate its URL and write the right bytes after the HEAD saw wrong
// ones. Deleting what the HEAD saw would delete those: the delete runs only
// once the row, locked, is still the expired upload the scan found.

// recheckETag is the ETag the fake store reports for whatever it holds.
const recheckETag = "etag-recheck"

// recheckStore is one key's bytes in a fake bucket. afterHead, when set, runs
// once, after a HEAD has read what it reports: the window between the
// reconciler's HEAD and its delete.
type recheckStore struct {
	mu        sync.Mutex
	present   bool
	size      int64
	deletes   int
	deleteErr error
	afterHead func()
}

func (s *recheckStore) Head(context.Context, string, string, storagepath.Path, string) (string, int64, string, string, error) {
	s.mu.Lock()
	present, size, hook := s.present, s.size, s.afterHead
	s.afterHead = nil
	s.mu.Unlock()
	if hook != nil {
		hook()
	}
	if !present {
		return "", 0, "", "", s3adapter.ErrObjectNotFound
	}
	return recheckETag, size, "", "", nil
}

func (s *recheckStore) DeleteObject(context.Context, string, string, storagepath.Path) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.deleteErr != nil {
		return s.deleteErr
	}
	s.deletes++
	s.present = false
	return nil
}

// write stores size bytes, as a PUT through the object's URL does.
func (s *recheckStore) write(size int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.present, s.size = true, size
}

// held reports what the store holds and how many deletes it took.
func (s *recheckStore) held() (present bool, size int64, deletes int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.present, s.size, s.deletes
}

// seedMismatchedUpload seeds a PENDING upload registered at registeredSize
// whose URL expired past the grace, and a store holding one byte more.
func seedMismatchedUpload(t *testing.T, ctx context.Context, pool *pgxpool.Pool, f fixture) (uuid.UUID, *recheckStore) {
	t.Helper()
	expired := time.Now().Add(-2 * discardPendingGrace)
	size := int64(registeredSize)
	id := seedObject(t, ctx, pool, objectrow.Row{
		TenantID: f.tenantID, CollectionID: f.collectionID, Path: "k-" + uuid.New().String()[:8],
		State: objectrow.StatePending, SizeBytes: &size, PresignExpiresAt: &expired,
	})
	store := &recheckStore{}
	store.write(registeredSize + 1)
	return id, store
}

// recheckReconciler reconciles through the real probe over store, logging to
// the returned observer.
func recheckReconciler(pool *pgxpool.Pool, store *recheckStore) (*worker.ReconcilerV2, *observer.ObservedLogs) {
	core, logs := observer.New(zap.InfoLevel)
	return worker.NewReconcilerV2(statemachine.New(pool), adapters.NewReconcilerProbe(sqlc.New(pool), store),
		worker.ReconcilerV2Config{PendingGraceTTL: discardPendingGrace, Events: worker.NewEventRecorder(nil)},
		zap.New(core)), logs
}

// A client regenerates its URL and writes the registered bytes after the
// reconciler's HEAD saw the wrong ones: the bytes and the row are kept, and
// the client's CompleteObject promotes them.
func TestReconcilerKeepsBytesWrittenThroughARegeneratedURL(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)
	id, store := seedMismatchedUpload(t, ctx, pool, f)
	store.afterHead = func() {
		if err := regenerate(ctx, sqlc.New(pool), pool, f, id); err != nil {
			t.Errorf("regenerate: %v", err)
		}
		store.write(registeredSize)
	}

	r, logs := recheckReconciler(pool, store)
	if err := r.RunOnce(ctx); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if present, size, deletes := store.held(); deletes != 0 || !present || size != registeredSize {
		t.Fatalf("store = present %v, %d bytes, %d deletes; want the regenerated upload's %d bytes kept",
			present, size, deletes, registeredSize)
	}
	if s := objectState(t, ctx, pool, id); s != objectrow.StatePending {
		t.Fatalf("state = %s, want PENDING", s)
	}
	requireLogged(t, logs, "upload changed since the scan (a regenerated URL, a completion, or gone); keeping its bytes and row")

	// The client's CompleteObject: a promote with what the store holds.
	if _, err := statemachine.New(pool).PromoteToAvailable(ctx, id, nil, recheckETag, registeredSize, "", "",
		statemachine.SourceRPC); err != nil {
		t.Fatalf("complete the regenerated upload: %v", err)
	}
	if s := objectState(t, ctx, pool, id); s != objectrow.StateAvailable {
		t.Errorf("state after completing = %s, want AVAILABLE", s)
	}
}

// With no regenerate, the mismatched bytes and the row both go.
func TestReconcilerDeletesMismatchedBytesAndRow(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)
	id, store := seedMismatchedUpload(t, ctx, pool, f)

	r, logs := recheckReconciler(pool, store)
	if err := r.RunOnce(ctx); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if present, _, deletes := store.held(); present || deletes != 1 {
		t.Fatalf("store = present %v, %d deletes; want the mismatched bytes deleted once", present, deletes)
	}
	if objectExists(t, ctx, pool, id) {
		t.Fatal("the mismatched upload's row was kept")
	}
	requireLogged(t, logs, "discarded object whose stored bytes broke its registration")
}

// A delete the store fails is the tick's failure, and keeps the row for the
// next tick.
func TestReconcilerReturnsAFailedMismatchedDelete(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)
	id, store := seedMismatchedUpload(t, ctx, pool, f)
	boom := errors.New("backend unreachable")
	store.deleteErr = boom

	r, logs := recheckReconciler(pool, store)
	if err := r.RunOnce(ctx); !errors.Is(err, boom) {
		t.Fatalf("reconcile = %v, want %v", err, boom)
	}
	requireLogged(t, logs, "failed to delete mismatched object bytes")
	if s := objectState(t, ctx, pool, id); s != objectrow.StatePending {
		t.Errorf("state = %s, want PENDING for the next tick", s)
	}
}

// A delete the bucket gate refuses is a deferral, not the tick's failure.
func TestReconcilerDefersARefusedMismatchedDeleteWithoutFailing(t *testing.T) {
	t.Parallel()
	for _, refusal := range backendRefusals {
		if refusal.reconcilerDeferral() != lineDeleteDeferred {
			continue // refused at the HEAD: TestReconcilerDefersAMismatchedDeleteOnABackendTheGateRefuses
		}
		t.Run(refusal.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			pool := startPostgres(t)
			f := seedFixture(t, ctx, pool)
			id, store := seedMismatchedUpload(t, ctx, pool, f)
			refusal.apply(t, ctx, pool, fixtureBackend(t, ctx, pool, f), true)

			r, logs := recheckReconciler(pool, store)
			if err := r.RunOnce(ctx); err != nil {
				t.Fatalf("reconcile = %v, want nil: a deferral is not a failure", err)
			}
			requireLogged(t, logs, lineDeleteDeferred)
			if _, _, deletes := store.held(); deletes != 0 {
				t.Errorf("%d deletes on a %s backend, want none", deletes, refusal.name)
			}
			if s := objectState(t, ctx, pool, id); s != objectrow.StatePending {
				t.Errorf("state = %s, want PENDING", s)
			}
		})
	}
}

// A regenerate that holds the row when the discard comes is waited out: the
// discard's lock waits for the regenerate's commit, rechecks the row it then
// reads, and keeps it with its bytes.
func TestDiscardAfterWaitsForARegenerateAndKeepsTheBytes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	f := seedFixture(t, ctx, pool)
	p := expiredUpload(t, ctx, pool, f)

	regenerating, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = regenerating.Rollback(ctx) }()
	var regeneratorPID int
	if err := regenerating.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&regeneratorPID); err != nil {
		t.Fatalf("pid: %v", err)
	}
	// The regenerate's UPDATE, held uncommitted: it holds the row.
	if err := regenerate(ctx, sqlc.New(regenerating), pool, f, p.ObjectID); err != nil {
		t.Fatalf("regenerate: %v", err)
	}

	type outcome struct {
		discarded, bytesDeleted bool
		err                     error
	}
	done := make(chan outcome, 1)
	go func() {
		var o outcome
		o.discarded, o.err = statemachine.New(pool).DiscardExpiredAfter(ctx, p.ObjectID, p.BucketID, discardPendingGrace,
			statemachine.FailedContentMismatch, func(context.Context) error {
				o.bytesDeleted = true
				return nil
			})
		done <- o
	}()
	waitBlockedBy(t, ctx, pool, regeneratorPID, func() bool {
		select {
		case o := <-done:
			t.Fatalf("the discard finished while the regenerate held the row: %+v", o)
		default:
		}
		return false
	})
	if err := regenerating.Commit(ctx); err != nil {
		t.Fatalf("commit the regenerate: %v", err)
	}
	if o := <-done; o.err != nil || o.discarded || o.bytesDeleted {
		t.Fatalf("DiscardExpiredAfter after a regenerate = %+v, want the row and its bytes kept", o)
	}
	if !objectExists(t, ctx, pool, p.ObjectID) {
		t.Fatal("the regenerated upload's row was discarded")
	}
}
