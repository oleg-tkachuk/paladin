package worker

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
	"uuid"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/bucketgate"
	"github.com/oleg-tkachuk/paladin/backend/internal/migstate"
)

// fakeMigRepo is an in-memory MigrationRepo: the migration, the provision
// states of its buckets, the movable objects, and what each call did.
type fakeMigRepo struct {
	m          StorageMigration
	provision  map[string]string
	movable    []MoveCandidate
	cleanable  []ObjectRef
	holds      MigrationHolds
	failedRuns int32
	moveErr    error
	repointErr error
	// rollbackErr is what StartRollback answers; nil starts it.
	rollbackErr error
	// rollbacks counts the StartRollback calls, refused or not.
	rollbacks int
	// refusals are the collections RecordRefusal recorded, in order.
	refusals    []string
	moved       []uuid.UUID
	repoints    []string
	transitions []string
	reasons     []string
	cleanedPast []string
	// sourceRetention is what Complete was asked to keep the source copies
	// for.
	sourceRetention time.Duration
	// settleWindow is what FinishRollback was asked to keep passing for.
	settleWindow time.Duration
}

// transitionSettled is what the fake records for Settle, which leaves the
// state as it is.
const transitionSettled = "settled"

func (f *fakeMigRepo) ListActive(context.Context, int) ([]StorageMigration, error) {
	return []StorageMigration{f.m}, nil
}

func (f *fakeMigRepo) BucketProvisionState(_ context.Context, _, bucket string) (string, error) {
	if s, ok := f.provision[bucket]; ok {
		return s, nil
	}
	return bucketgate.ProvisionReady, nil
}

func (f *fakeMigRepo) EnterMoving(_ context.Context, _ MigrationRead, source, target MigrationBucket, _ time.Duration) (Repointed, error) {
	if f.repointErr != nil {
		return Repointed{}, f.repointErr
	}
	f.transitions = append(f.transitions, MigStateMoving)
	f.repoints = append(f.repoints, source.Bucket+">"+target.Bucket+":"+LayoutDedicated)
	return Repointed{}, nil
}

func (f *fakeMigRepo) Repoint(_ context.Context, _ MigrationRead, from, to MigrationBucket, layout string, _ time.Duration) (Repointed, error) {
	f.repoints = append(f.repoints, from.Bucket+">"+to.Bucket+":"+layout)
	return Repointed{}, f.repointErr
}

func (f *fakeMigRepo) ListMovable(_ context.Context, _ MigrationRead, _ MigrationBucket, after uuid.UUID, limit int) ([]MoveCandidate, error) {
	var out []MoveCandidate
	for _, c := range f.movable {
		if strings.Compare(c.ID.String(), after.String()) > 0 && len(out) < limit {
			out = append(out, c)
		}
	}
	return out, nil
}

func (f *fakeMigRepo) MoveObject(ctx context.Context, _ MigrationRead, _, _ MigrationBucket, c MoveCandidate, fn func(context.Context, MoveCandidate) (Moved, error)) (bool, error) {
	if f.moveErr != nil {
		return false, f.moveErr
	}
	if _, err := fn(ctx, c); err != nil {
		return false, err
	}
	f.moved = append(f.moved, c.ID)
	return true, nil
}

func (f *fakeMigRepo) Holds(context.Context, MigrationRead, MigrationBucket) (MigrationHolds, error) {
	return f.holds, nil
}

func (f *fakeMigRepo) RecordPass(_ context.Context, _ MigrationRead, failed bool, _ int64) (int32, error) {
	if failed {
		f.failedRuns++
	} else {
		f.failedRuns = 0
	}
	return f.failedRuns, nil
}

func (f *fakeMigRepo) Complete(_ context.Context, _ MigrationRead, sourceRetention time.Duration) error {
	f.transitions = append(f.transitions, MigStateCompleted)
	f.sourceRetention = sourceRetention
	return nil
}

func (f *fakeMigRepo) ListCleanable(_ context.Context, _ MigrationRead, _ MigrationBucket, afterCollection, afterKey string, limit int) ([]ObjectRef, error) {
	var out []ObjectRef
	for _, o := range f.cleanable {
		if o.Collection+"/"+o.Key > afterCollection+"/"+afterKey && len(out) < limit {
			out = append(out, o)
		}
	}
	return out, nil
}

func (f *fakeMigRepo) AdvanceCleanup(ctx context.Context, _ MigrationRead, collection, key string, del func(context.Context) error) error {
	if err := del(ctx); err != nil {
		return err
	}
	f.cleanedPast = append(f.cleanedPast, collection+"/"+key)
	f.m.CursorCollection, f.m.CursorKey = collection, key
	return nil
}

func (f *fakeMigRepo) MarkCleaned(context.Context, MigrationRead) error {
	f.transitions = append(f.transitions, MigStateCleaned)
	return nil
}

// RecordRefusal records collection on the migration as the repository does,
// so the next ListActive reads it back.
func (f *fakeMigRepo) RecordRefusal(_ context.Context, _ MigrationRead, collection string, at time.Time) error {
	f.refusals = append(f.refusals, collection)
	f.m.RefusedCollection, f.m.RefusedAt = collection, at
	return nil
}

func (f *fakeMigRepo) StartRollback(_ context.Context, _ MigrationRead, reason string, target, source MigrationBucket, _ time.Duration) (Repointed, error) {
	f.rollbacks++
	if f.rollbackErr != nil {
		return Repointed{}, f.rollbackErr
	}
	f.transitions = append(f.transitions, MigStateRollingBack)
	f.reasons = append(f.reasons, reason)
	f.repoints = append(f.repoints, target.Bucket+">"+source.Bucket+":"+LayoutShared)
	return Repointed{}, nil
}

func (f *fakeMigRepo) FinishRollback(_ context.Context, _ MigrationRead, settleWindow time.Duration) error {
	f.transitions = append(f.transitions, MigStateFailed)
	f.settleWindow = settleWindow
	return nil
}

func (f *fakeMigRepo) Settle(context.Context, MigrationRead) error {
	f.transitions = append(f.transitions, transitionSettled)
	return nil
}

func (f *fakeMigRepo) Fail(_ context.Context, _ MigrationRead, reason string) error {
	f.transitions = append(f.transitions, MigStateFailed)
	f.reasons = append(f.reasons, reason)
	return nil
}

// fakeBytes is a store: the ETag and size at each location, and a log of
// copies and deletes.
type fakeBytes struct {
	etag    map[string]string
	size    map[string]int64
	copies  []string
	deletes []string
	// copySize, when set, is what a copy comes out as.
	copySize *int64
	// copyETag, when set, is the ETag a copy reports.
	copyETag string
}

// migTenant is the tenant every test migration moves.
var migTenant = uuid.MustParse("0190a3b2-7c4d-7e8f-9a0b-1c2d3e4f5a6b")

// migRowSegment is the segment migStorageKey puts between the tenant and the
// key: a row's own layout, which no collection composes, so a location the
// fake store finds was read from the row (ADR-0052).
const migRowSegment = "_row/"

// migStorageKey is the path a test object of key records.
func migStorageKey(key string) string { return migTenant.String() + "/" + migRowSegment + key }

// locKey names l in the fake store: its bucket and its path past the tenant.
func locKey(l CopyLocation) string {
	return l.Bucket + "|" + strings.TrimPrefix(l.Path.String(), migTenant.String()+"/")
}

func (s *fakeBytes) CopyObject(_ context.Context, src, dst CopyLocation) error {
	s.copies = append(s.copies, locKey(src)+">"+locKey(dst))
	size, etag := s.size[locKey(src)], s.etag[locKey(src)]
	if s.copySize != nil {
		size = *s.copySize
	}
	if s.copyETag != "" {
		etag = s.copyETag
	}
	s.size[locKey(dst)], s.etag[locKey(dst)] = size, etag
	return nil
}

func (s *fakeBytes) DeleteObject(_ context.Context, l CopyLocation) error {
	s.deletes = append(s.deletes, locKey(l))
	return nil
}

func (s *fakeBytes) HeadObject(_ context.Context, l CopyLocation) (int64, error) {
	size, ok := s.size[locKey(l)]
	if !ok {
		return 0, fmt.Errorf("head %s: %w", locKey(l), ErrObjectMissing)
	}
	return size, nil
}

func (s *fakeBytes) ObjectETag(_ context.Context, l CopyLocation) (string, error) {
	etag, ok := s.etag[locKey(l)]
	if !ok {
		return "", fmt.Errorf("etag %s: %w", locKey(l), ErrObjectMissing)
	}
	return etag, nil
}

// The digests the tests put in buckets.
const (
	etagA = "0123456789abcdef0123456789abcdef"
	etagB = "fedcba9876543210fedcba9876543210"
)

func newMigration(state string) StorageMigration {
	return StorageMigration{
		TenantID: migTenant,
		Source:   MigrationBucket{ID: uuid.New(), BackendID: "be", Bucket: "shared"},
		Target:   MigrationBucket{ID: uuid.New(), BackendID: "be", Bucket: "dedicated"},
		State:    state,
	}
}

// candidate is an object of size 3 in collection c with ETag etag in the
// source, put there in s.
func candidate(s *fakeBytes, bucket, key, etag string) MoveCandidate {
	c := MoveCandidate{ID: uuid.NewV7(), Collection: "c", Key: key, StorageKey: migStorageKey(key), SizeBytes: 3, ETag: etag}
	s.size[bucket+"|"+migRowSegment+key], s.etag[bucket+"|"+migRowSegment+key] = 3, etag
	return c
}

func newStore() *fakeBytes {
	return &fakeBytes{etag: map[string]string{}, size: map[string]int64{}}
}

func newMigWorker(repo *fakeMigRepo, s *fakeBytes) *StorageMigrationWorker {
	return &StorageMigrationWorker{Repo: repo, Copier: s, Deleter: s, Header: s, Identity: s, CopyBatch: 2}
}

// A switch the schema refuses fails the migration, recording the collection:
// the transition took nothing pointed with it, and retrying cannot change the
// answer.
func TestStepProvisioningFailsARefusedSwitch(t *testing.T) {
	repo := &fakeMigRepo{m: newMigration(MigStateProvisioning), repointErr: RebindRefused("docs", errors.New("check violation"))}
	if err := newMigWorker(repo, newStore()).Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(repo.transitions) != fmt.Sprint([]string{MigStateFailed}) {
		t.Fatalf("transitions %v, want failed", repo.transitions)
	}
	if want := fmt.Sprintf(reasonRebindRefused, "docs"); len(repo.reasons) != 1 || repo.reasons[0] != want {
		t.Errorf("reasons %v, want %q", repo.reasons, want)
	}
}

// A ready target starts the moves; a failed one fails the migration with
// nothing changed; a pending one is waited for.
func TestStepProvisioning(t *testing.T) {
	for state, want := range map[string][]string{
		bucketgate.ProvisionReady:   {MigStateMoving},
		bucketgate.ProvisionFailed:  {MigStateFailed},
		bucketgate.ProvisionPending: nil,
	} {
		repo := &fakeMigRepo{m: newMigration(MigStateProvisioning), provision: map[string]string{"dedicated": state}}
		if err := newMigWorker(repo, newStore()).Tick(context.Background()); err != nil {
			t.Fatalf("%s: %v", state, err)
		}
		if fmt.Sprint(repo.transitions) != fmt.Sprint(want) {
			t.Errorf("target %s: transitions %v, want %v", state, repo.transitions, want)
		}
	}
}

// A pass points the tenant's uploads at the target, moves every movable
// object over as many ticks as its batches take, and completes the
// migration when nothing holds the source.
func TestMovingPassMovesEveryObjectAndCompletes(t *testing.T) {
	s := newStore()
	m := newMigration(MigStateMoving)
	repo := &fakeMigRepo{m: m, holds: MigrationHolds{}}
	for _, k := range []string{"a", "b", "c"} {
		repo.movable = append(repo.movable, candidate(s, "shared", k, etagA))
	}
	w := newMigWorker(repo, s)
	for range 2 {
		if err := w.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if len(repo.moved) != 3 {
		t.Fatalf("moved %d objects, want 3", len(repo.moved))
	}
	if repo.repoints[0] != "shared>dedicated:"+LayoutDedicated {
		t.Errorf("repointed %v, want the source at the target", repo.repoints)
	}
	if fmt.Sprint(repo.transitions) != fmt.Sprint([]string{MigStateCompleted}) {
		t.Errorf("transitions %v, want completed", repo.transitions)
	}
	if s.size["dedicated|_row/a"] != 3 {
		t.Error("the copy is not in the target")
	}
}

// holdsOfEachKind is one of each thing that keeps the bucket being emptied
// in use.
var holdsOfEachKind = map[string]MigrationHolds{
	"an object placed there": {Placed: 1},
	"an upload anchored":     {Anchored: 1},
	"a multipart session":    {Sessions: 1},
	"a collection bound":     {Bound: 1},
}

// Anything that still holds the source — an object placed there, an
// anchor, a session, a binding — keeps the migration moving.
func TestMovingWaitsForWhatHoldsTheSource(t *testing.T) {
	for name, h := range holdsOfEachKind {
		repo := &fakeMigRepo{m: newMigration(MigStateMoving), holds: h}
		if err := newMigWorker(repo, newStore()).Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
		if len(repo.transitions) != 0 {
			t.Errorf("%s: transitions %v, want none", name, repo.transitions)
		}
	}
}

// A target that leaves ready rolls the migration back; a schema that refuses
// to move a collection does too.
func TestMovingRollsBackWhenTheTargetCannotTakeTheObjects(t *testing.T) {
	repo := &fakeMigRepo{m: newMigration(MigStateMoving), provision: map[string]string{"dedicated": bucketgate.ProvisionDeleting}}
	if err := newMigWorker(repo, newStore()).Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(repo.transitions) != fmt.Sprint([]string{MigStateRollingBack}) || !strings.Contains(repo.reasons[0], bucketgate.ProvisionDeleting) {
		t.Fatalf("transitions %v reasons %v, want a rollback naming the target's state", repo.transitions, repo.reasons)
	}

	repo = &fakeMigRepo{m: newMigration(MigStateMoving), repointErr: RebindRefused("docs", errors.New("check violation"))}
	if err := newMigWorker(repo, newStore()).Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(repo.transitions) != fmt.Sprint([]string{MigStateRollingBack}) || !strings.Contains(repo.reasons[0], `"docs"`) {
		t.Fatalf("transitions %v reasons %v, want a rollback naming the collection", repo.transitions, repo.reasons)
	}
}

// Moves that keep failing their verification roll the migration back after
// migstate.MaxFailedPasses passes in a row; fewer do not.
func TestMovingRollsBackAfterPassesOfFailedMoves(t *testing.T) {
	s := newStore()
	repo := &fakeMigRepo{m: newMigration(MigStateMoving), holds: MigrationHolds{Placed: 1}}
	c := candidate(s, "shared", "bad", etagA)
	s.etag["shared|_row/bad"] = etagB // the source holds other bytes than the row records
	repo.movable = []MoveCandidate{c}
	w := newMigWorker(repo, s)
	for pass := 1; pass <= migstate.MaxFailedPasses; pass++ {
		if err := w.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
		rolledBack := len(repo.transitions) > 0
		if want := pass == migstate.MaxFailedPasses; rolledBack != want {
			t.Fatalf("after %d failed passes rolled back = %v, want %v", pass, rolledBack, want)
		}
	}
	if !strings.Contains(repo.reasons[0], "c/bad") {
		t.Errorf("reason %q does not name the object", repo.reasons[0])
	}
}

// A rollback moves the objects placed in the target back into the source,
// points uploads at the source with the shared layout, and fails the
// migration once nothing holds the target.
func TestRollingBackMovesBackAndFails(t *testing.T) {
	s := newStore()
	repo := &fakeMigRepo{m: newMigration(MigStateRollingBack), holds: MigrationHolds{}}
	repo.movable = []MoveCandidate{candidate(s, "dedicated", "a", etagA)}
	if err := newMigWorker(repo, s).Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if repo.repoints[0] != "dedicated>shared:"+LayoutShared {
		t.Errorf("repointed %v, want the target at the source", repo.repoints)
	}
	if s.size["shared|_row/a"] != 3 {
		t.Error("the object was not copied back into the source")
	}
	if fmt.Sprint(repo.transitions) != fmt.Sprint([]string{MigStateFailed}) {
		t.Errorf("transitions %v, want failed", repo.transitions)
	}
}

// The rollback's end keeps the failed migration passing for the worker's
// settle window.
func TestRollingBackFailsWithItsSettleWindow(t *testing.T) {
	repo := &fakeMigRepo{m: newMigration(MigStateRollingBack)}
	w := newMigWorker(repo, newStore())
	w.RollbackSettleWindow = time.Hour
	if err := w.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if repo.settleWindow != time.Hour {
		t.Errorf("settle window %v, want the worker's %v", repo.settleWindow, time.Hour)
	}
}

// A rolled-back migration keeps passing after it failed: a request that read
// the target binding before the switch back may anchor an upload to the
// target, or bind a collection to it, after the rollback ended. The pass
// points the uploads at the source again and moves the straggler back; the
// migration settles only past settle_after with nothing holding the target,
// and never completes.
func TestFailedMovesStragglersBackUntilSettled(t *testing.T) {
	s := newStore()
	now := time.Now()
	m := newMigration(MigStateFailed)
	m.SettleAfter = now.Add(time.Hour)
	repo := &fakeMigRepo{m: m}
	repo.movable = []MoveCandidate{candidate(s, "dedicated", "late", etagA)}
	w := newMigWorker(repo, s)
	w.Now = func() time.Time { return now }
	if err := w.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(repo.repoints) == 0 || repo.repoints[0] != "dedicated>shared:"+LayoutShared {
		t.Fatalf("repointed %v, want the uploads pointed at the source", repo.repoints)
	}
	if s.size["shared|_row/late"] != 3 || len(repo.moved) != 1 {
		t.Fatalf("moved %v; want the straggler moved back into the source", repo.moved)
	}
	if len(repo.transitions) != 0 {
		t.Fatalf("transitions %v before settle_after, want none", repo.transitions)
	}

	repo.movable = nil
	w.Now = func() time.Time { return now.Add(2 * time.Hour) }
	for name, h := range holdsOfEachKind {
		repo.holds = h
		if err := w.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
		if len(repo.transitions) != 0 {
			t.Fatalf("%s: transitions %v; want the passes to go on while the target is held", name, repo.transitions)
		}
	}
	repo.holds = MigrationHolds{}
	if err := w.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(repo.transitions) != fmt.Sprint([]string{transitionSettled}) {
		t.Errorf("transitions %v, want settled", repo.transitions)
	}
}

// A failed migration whose source left ready waits for it, as a rollback
// does.
func TestFailedWaitsForItsSource(t *testing.T) {
	repo := &fakeMigRepo{m: newMigration(MigStateFailed), provision: map[string]string{"shared": bucketgate.ProvisionDeleting}}
	if err := newMigWorker(repo, newStore()).Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(repo.repoints) != 0 || len(repo.transitions) != 0 {
		t.Errorf("repointed %v, transitions %v; want nothing", repo.repoints, repo.transitions)
	}
}

// A move is verified before it is placed: the source must hold the bytes
// the row records, and the copy must come out at the row's size and, where
// both are plain MD5 digests, with the source's digest.
func TestMoveBytesVerifiesTheCopy(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		prepare  func(s *fakeBytes, c *MoveCandidate)
		mismatch bool
	}{
		"a clean copy":                     {func(*fakeBytes, *MoveCandidate) {}, false},
		"the source holds other bytes":     {func(s *fakeBytes, _ *MoveCandidate) { s.etag["shared|_row/k"] = etagB }, true},
		"the copy comes out another size":  {func(s *fakeBytes, _ *MoveCandidate) { short := int64(2); s.copySize = &short }, true},
		"the copy has another digest":      {func(s *fakeBytes, _ *MoveCandidate) { s.copyETag = etagB }, true},
		"a multipart ETag is not compared": {func(s *fakeBytes, _ *MoveCandidate) { s.copyETag = etagB + "-2" }, false},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStore()
			m := newMigration(MigStateMoving)
			c := candidate(s, "shared", "k", etagA)
			tc.prepare(s, &c)
			w := newMigWorker(&fakeMigRepo{m: m}, s)
			_, err := w.moveObjectBytes(ctx, w.log(), m, m.Source, m.Target, c)
			if got := errors.Is(err, ErrMoveMismatch); got != tc.mismatch {
				t.Fatalf("err = %v, want mismatch %v", err, tc.mismatch)
			}
		})
	}
}

// A trashed object whose bytes a delete straight from the bucket took moves
// without a copy.
func TestMoveBytesOfATrashedObjectWithoutBytes(t *testing.T) {
	s := newStore()
	m := newMigration(MigStateMoving)
	w := newMigWorker(&fakeMigRepo{m: m}, s)
	c := MoveCandidate{ID: uuid.NewV7(), Collection: "c", Key: "gone", StorageKey: migStorageKey("gone"), Trashed: true}
	if _, err := w.moveObjectBytes(context.Background(), w.log(), m, m.Source, m.Target, c); err != nil {
		t.Fatalf("moveObjectBytes: %v", err)
	}
	if len(s.copies) != 0 {
		t.Fatalf("copied %v, want nothing", s.copies)
	}
}

// The cleanup waits for cleanup_after, then deletes the source copy of every
// object in the target, batch by batch, and marks the migration cleaned.
func TestCompletedCleansTheSourceAfterItsRetention(t *testing.T) {
	s := newStore()
	now := time.Now()
	m := newMigration(MigStateCompleted)
	m.CleanupAfter = now.Add(time.Hour)
	repo := &fakeMigRepo{m: m, cleanable: []ObjectRef{{Collection: "c", Key: "a", StorageKey: migStorageKey("a")}, {Collection: "c", Key: "b", StorageKey: migStorageKey("b")}, {Collection: "c", Key: "c", StorageKey: migStorageKey("c")}}}
	w := newMigWorker(repo, s)
	w.Now = func() time.Time { return now }
	if err := w.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(s.deletes) != 0 {
		t.Fatalf("deleted %v before cleanup_after", s.deletes)
	}
	w.Now = func() time.Time { return now.Add(2 * time.Hour) }
	for range 3 {
		if err := w.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if fmt.Sprint(s.deletes) != fmt.Sprint([]string{"shared|_row/a", "shared|_row/b", "shared|_row/c"}) {
		t.Errorf("deleted %v, want every source copy", s.deletes)
	}
	if fmt.Sprint(repo.transitions) != fmt.Sprint([]string{MigStateCleaned}) {
		t.Errorf("transitions %v, want cleaned", repo.transitions)
	}
}

// The completion is decided on the rows alone: with nothing placed,
// anchored, in session or bound, the source is clear — no clock is waited
// for — and the source copies are kept for the configured retention.
func TestMovingCompletesOnTheRowsAlone(t *testing.T) {
	if !(MigrationHolds{}).Clear() {
		t.Fatal("no holds is not clear")
	}
	for name, h := range holdsOfEachKind {
		if h.Clear() {
			t.Errorf("%s: clear, want held", name)
		}
	}
	const retention = 3 * time.Hour
	repo := &fakeMigRepo{m: newMigration(MigStateMoving)}
	w := newMigWorker(repo, newStore())
	w.WriteWindow, w.SourceCopyRetention = 7*24*time.Hour, retention
	if err := w.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(repo.transitions) != fmt.Sprint([]string{MigStateCompleted}) {
		t.Fatalf("transitions %v, want completed on the first pass", repo.transitions)
	}
	if repo.sourceRetention != retention {
		t.Errorf("source copies kept for %v, want the source copy retention %v", repo.sourceRetention, retention)
	}
}

// A completed migration keeps passing: an object a request anchored to the
// source after the completion is moved, a collection bound there is pointed
// at the target, and the cleanup waits while anything holds the source —
// past cleanup_after too.
func TestCompletedMovesStragglersBeforeTheCleanup(t *testing.T) {
	s := newStore()
	now := time.Now()
	m := newMigration(MigStateCompleted)
	m.CleanupAfter = now.Add(-time.Hour)
	repo := &fakeMigRepo{m: m, cleanable: []ObjectRef{{Collection: "c", Key: "a", StorageKey: migStorageKey("a")}}}
	repo.movable = []MoveCandidate{candidate(s, "shared", "late", etagA)}
	w := newMigWorker(repo, s)
	w.Now = func() time.Time { return now }
	for name, h := range holdsOfEachKind {
		repo.holds = h
		if err := w.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
		if len(s.deletes) != 0 || len(repo.transitions) != 0 {
			t.Fatalf("%s: deleted %v, transitions %v; want the cleanup to wait", name, s.deletes, repo.transitions)
		}
	}
	if len(repo.moved) == 0 || repo.repoints[0] != "shared>dedicated:"+LayoutDedicated {
		t.Fatalf("moved %v, repointed %v; want the straggler moved and the uploads pointed at the target", repo.moved, repo.repoints)
	}
	repo.holds, repo.movable = MigrationHolds{}, nil
	for range 2 {
		if err := w.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if fmt.Sprint(s.deletes) != fmt.Sprint([]string{"shared|_row/a"}) || fmt.Sprint(repo.transitions) != fmt.Sprint([]string{MigStateCleaned}) {
		t.Errorf("deleted %v, transitions %v; want the source cleaned once nothing holds it", s.deletes, repo.transitions)
	}
}

// A completed migration whose target left ready waits: nothing is moved,
// cleaned or rolled back.
func TestCompletedWaitsForItsTarget(t *testing.T) {
	m := newMigration(MigStateCompleted)
	m.CleanupAfter = time.Now().Add(-time.Hour)
	repo := &fakeMigRepo{m: m, provision: map[string]string{"dedicated": bucketgate.ProvisionDeleting},
		cleanable: []ObjectRef{{Collection: "c", Key: "a", StorageKey: migStorageKey("a")}}}
	s := newStore()
	if err := newMigWorker(repo, s).Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(repo.repoints) != 0 || len(s.deletes) != 0 || len(repo.transitions) != 0 {
		t.Errorf("repointed %v, deleted %v, transitions %v; want nothing", repo.repoints, s.deletes, repo.transitions)
	}
}

// A move that fails for a reason other than its verification ends the tick,
// and the next one tries the same object again.
func TestAFailedMoveIsRetried(t *testing.T) {
	s := newStore()
	repo := &fakeMigRepo{m: newMigration(MigStateMoving), moveErr: errors.New("conn reset")}
	repo.movable = []MoveCandidate{candidate(s, "shared", "a", etagA)}
	w := newMigWorker(repo, s)
	if err := w.Tick(context.Background()); err == nil {
		t.Fatal("the failed move was not reported")
	}
	repo.moveErr = nil
	if err := w.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(repo.moved) != 1 {
		t.Fatalf("moved %d, want the object retried and moved", len(repo.moved))
	}
}

// refusingWorker is a worker on repo whose clock reads *now, logging to an
// observer.
func refusingWorker(repo *fakeMigRepo, now *time.Time) (*StorageMigrationWorker, *observer.ObservedLogs) {
	core, logs := observer.New(zapcore.DebugLevel)
	w := newMigWorker(repo, newStore())
	w.Logger, w.Now = zap.New(core), func() time.Time { return *now }
	return w, logs
}

// errorLines counts the lines at Error that name collection.
func errorLines(logs *observer.ObservedLogs, collection string) int {
	n := 0
	for _, e := range logs.FilterLevelExact(zapcore.ErrorLevel).All() {
		if e.ContextMap()["collection"] == collection {
			n++
		}
	}
	return n
}

// A rollback the schema refuses to switch back is recorded with its
// collection and logged at Error once; the worker leaves the migration alone
// for the back-off rather than every tick, and tries again after it.
func TestARefusedRollbackIsRecordedAndBackedOff(t *testing.T) {
	now := time.Now()
	repo := &fakeMigRepo{
		m:           newMigration(MigStateMoving),
		provision:   map[string]string{"dedicated": bucketgate.ProvisionDeleting},
		rollbackErr: RebindRefused("docs", errors.New("check violation")),
	}
	w, logs := refusingWorker(repo, &now)
	for range 3 {
		if err := w.Tick(context.Background()); err != nil {
			t.Fatalf("a refused rollback is reported as a step to retry: %v", err)
		}
	}
	if repo.rollbacks != 1 || fmt.Sprint(repo.refusals) != "[docs]" || len(repo.transitions) != 0 {
		t.Fatalf("rollbacks %d, refusals %v, transitions %v; want one refused try, recorded, nothing moved",
			repo.rollbacks, repo.refusals, repo.transitions)
	}
	if n := errorLines(logs, "docs"); n != 1 {
		t.Errorf("%d lines at Error name the collection, want 1", n)
	}

	now = now.Add(DefaultRefusedRebindBackoff)
	if err := w.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if repo.rollbacks != 2 || len(repo.refusals) != 2 {
		t.Fatalf("after the back-off: rollbacks %d, refusals %v; want the rollback tried again and recorded", repo.rollbacks, repo.refusals)
	}
	if n := errorLines(logs, "docs"); n != 1 {
		t.Errorf("the same refusal again logged %d lines at Error, want still 1", n)
	}

	repo.rollbackErr = nil
	now = now.Add(DefaultRefusedRebindBackoff)
	if err := w.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(repo.transitions) != fmt.Sprint([]string{MigStateRollingBack}) {
		t.Fatalf("transitions %v once the schema accepts, want the rollback", repo.transitions)
	}
}

// A rollback's pass whose switch back the schema refuses is recorded and
// backed off the same way.
func TestARefusedReversePassIsRecordedAndBackedOff(t *testing.T) {
	now := time.Now()
	repo := &fakeMigRepo{m: newMigration(MigStateRollingBack), repointErr: RebindRefused("docs", errors.New("check violation"))}
	w, logs := refusingWorker(repo, &now)
	for range 3 {
		if err := w.Tick(context.Background()); err != nil {
			t.Fatalf("a refused switch back is reported as a step to retry: %v", err)
		}
	}
	if len(repo.repoints) != 1 || fmt.Sprint(repo.refusals) != "[docs]" {
		t.Fatalf("repoints %v, refusals %v; want one refused try, recorded", repo.repoints, repo.refusals)
	}
	if n := errorLines(logs, "docs"); n != 1 {
		t.Errorf("%d lines at Error name the collection, want 1", n)
	}
}

func TestPlainMD5(t *testing.T) {
	for etag, want := range map[string]bool{etagA: true, strings.ToUpper(etagA): true, etagA + "-2": false, "": false, strings.Repeat("g", md5HexLength): false} {
		if got := plainMD5(etag); got != want {
			t.Errorf("plainMD5(%q) = %v, want %v", etag, got, want)
		}
	}
}

// A move copies every older version with the object, verified as the
// object's bytes are, and reports the ETag the bucket being filled gave each.
func TestMoveCopiesEveryVersion(t *testing.T) {
	s := newStore()
	m := newMigration(MigStateMoving)
	c := candidate(s, "shared", "k", etagA)
	older := candidate(s, "shared", "k-old", etagB)
	c.Versions = []VersionCopy{{StorageKey: older.StorageKey, SizeBytes: older.SizeBytes, ETag: etagB}}
	w := newMigWorker(&fakeMigRepo{m: m}, s)

	out, err := w.moveObjectBytes(context.Background(), w.log(), m, m.Source, m.Target, c)
	if err != nil {
		t.Fatalf("moveObjectBytes: %v", err)
	}
	if want := []string{"shared|_row/k>dedicated|_row/k", "shared|_row/k-old>dedicated|_row/k-old"}; fmt.Sprint(s.copies) != fmt.Sprint(want) {
		t.Fatalf("copied %v, want %v", s.copies, want)
	}
	if out.ETag != etagA || out.VersionETags[older.StorageKey] != etagB {
		t.Errorf("moved %+v, want the copies' ETags", out)
	}
}

// An older version is verified too: a copy that does not match fails the
// move, and the object stays where it is.
func TestMoveRefusesAVersionThatDoesNotVerify(t *testing.T) {
	s := newStore()
	m := newMigration(MigStateMoving)
	c := candidate(s, "shared", "k", etagA)
	older := candidate(s, "shared", "k-old", etagB)
	c.Versions = []VersionCopy{{StorageKey: older.StorageKey, SizeBytes: older.SizeBytes, ETag: etagA}}
	w := newMigWorker(&fakeMigRepo{m: m}, s)

	if _, err := w.moveObjectBytes(context.Background(), w.log(), m, m.Source, m.Target, c); !errors.Is(err, ErrMoveMismatch) {
		t.Fatalf("err = %v, want a mismatch", err)
	}
}

// An older version left behind by a migration before versions moved has no
// bytes to copy, and the object moves without them.
func TestMoveSkipsAVersionWithoutBytes(t *testing.T) {
	s := newStore()
	m := newMigration(MigStateMoving)
	c := candidate(s, "shared", "k", etagA)
	c.Versions = []VersionCopy{{StorageKey: migStorageKey("left-behind"), SizeBytes: 3, ETag: etagB}}
	w := newMigWorker(&fakeMigRepo{m: m}, s)

	if _, err := w.moveObjectBytes(context.Background(), w.log(), m, m.Source, m.Target, c); err != nil {
		t.Fatalf("moveObjectBytes: %v", err)
	}
	if len(s.copies) != 1 {
		t.Errorf("copied %v, want the object's bytes only", s.copies)
	}
}

// The cleanup deletes the source copy of every version of an object with
// the object's own.
func TestCleanupDeletesEveryVersionsSourceCopy(t *testing.T) {
	s := newStore()
	m := newMigration(MigStateCompleted)
	m.CleanupAfter = time.Now().Add(-time.Hour)
	repo := &fakeMigRepo{m: m, cleanable: []ObjectRef{{Collection: "c", Key: "a", StorageKey: migStorageKey("a"),
		VersionKeys: []string{migStorageKey("a-1"), migStorageKey("a-2")}}}}
	w := newMigWorker(repo, s)
	for range 2 {
		if err := w.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if want := []string{"shared|_row/a", "shared|_row/a-1", "shared|_row/a-2"}; fmt.Sprint(s.deletes) != fmt.Sprint(want) {
		t.Errorf("deleted %v, want %v", s.deletes, want)
	}
}
