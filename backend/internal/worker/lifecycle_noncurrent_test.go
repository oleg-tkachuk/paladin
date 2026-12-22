package worker

import (
	"context"
	"errors"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	"github.com/oleg-tkachuk/paladin/backend/internal/api/data/v1/bucketgate"
	"github.com/oleg-tkachuk/paladin/backend/internal/eventtype"
	"github.com/oleg-tkachuk/paladin/backend/internal/filter/cel"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
)

// noncurrentKeep is how many noncurrent versions the test rule keeps.
const noncurrentKeep = 2

type fakeExpirableSource struct {
	versions   []ExpirableVersion
	cutoff     time.Time
	keepNewest uint32
	err        error
}

func (f *fakeExpirableSource) IterateExpirableVersions(_ context.Context, _ uuid.UUID, _ string, cutoff time.Time, keepNewest uint32, cb func(ExpirableVersion) error) error {
	f.cutoff, f.keepNewest = cutoff, keepNewest
	if f.err != nil {
		return f.err
	}
	for _, v := range f.versions {
		if err := cb(v); err != nil {
			return err
		}
	}
	return nil
}

// fakeVersionDeleter deletes every version but those in refuse, which it
// answers with their error; a version in current is the one its object
// reads as, so the delete asks checkReplacement, as the state machine does.
type fakeVersionDeleter struct {
	refuse  map[uuid.UUID]error
	current map[uuid.UUID]bool
	deleted []uuid.UUID
	rvs     []int64
	bypass  bool
}

func (f *fakeVersionDeleter) DeleteVersionInTx(ctx context.Context, _, versionID uuid.UUID, rv int64, bypass bool,
	check func(context.Context, string) error, onDeleted func(context.Context, pgx.Tx, statemachine.VersionDeletion) error,
) (statemachine.VersionDeletion, error) {
	f.rvs = append(f.rvs, rv)
	f.bypass = f.bypass || bypass
	if err := f.refuse[versionID]; err != nil {
		return statemachine.VersionDeletion{}, err
	}
	if f.current[versionID] {
		if err := check(ctx, "replacement-key"); err != nil {
			return statemachine.VersionDeletion{}, err
		}
	}
	d := statemachine.VersionDeletion{StorageKey: "key-of-" + versionID.String()}
	if err := onDeleted(ctx, nil, d); err != nil {
		return statemachine.VersionDeletion{}, err
	}
	f.deleted = append(f.deleted, versionID)
	return d, nil
}

type fakeCopyOwer struct {
	owed []uuid.UUID
	err  error
}

func (f *fakeCopyOwer) OweMigrationCopiesTx(_ context.Context, _ pgx.Tx, _, objectID uuid.UUID) error {
	f.owed = append(f.owed, objectID)
	return f.err
}

type fakeVersionEvents struct{ events []Event }

func (f *fakeVersionEvents) RecordTx(_ context.Context, _ pgx.Tx, _ string, evt Event) error {
	f.events = append(f.events, evt)
	return nil
}

type fakeVersionQuota struct{ credited []int64 }

func (f *fakeVersionQuota) OnVersionDeleted(_ context.Context, _, _ uuid.UUID, size int64) error {
	f.credited = append(f.credited, size)
	return nil
}

type noncurrentFixture struct {
	w       *LifecycleWorker
	src     *fakeExpirableSource
	deleter *fakeVersionDeleter
	owed    *fakeCopyOwer
	events  *fakeVersionEvents
	quota   *fakeVersionQuota
	soft    *fakeSoftDeleter
	bind    CollectionBinding
	bucket  admindomain.Bucket
	logs    *observer.ObservedLogs
}

// newNoncurrentFixture is one bucket whose one rule expires versions
// noncurrent for the test window, keeping two, with the versions listed by the
// source.
func newNoncurrentFixture(state bucketgate.State, match string, versions ...ExpirableVersion) noncurrentFixture {
	bind := CollectionBinding{TenantID: uuid.NewV7(), Collection: "docs"}
	bucket := admindomain.Bucket{
		BackendID: "primary", BucketName: "paladin-docs",
		LifecycleRules: []admindomain.LifecycleRule{{
			ID: "old-versions", Enabled: true, Match: match,
			NoncurrentExpiration: &admindomain.LifecycleNoncurrentExpiration{After: lifecycleTestWindow, KeepNewest: noncurrentKeep},
		}},
	}
	core, logs := observer.New(zapcore.InfoLevel)
	f := noncurrentFixture{
		src: &fakeExpirableSource{versions: versions}, deleter: &fakeVersionDeleter{},
		owed: &fakeCopyOwer{}, events: &fakeVersionEvents{}, quota: &fakeVersionQuota{},
		soft: &fakeSoftDeleter{}, bind: bind, bucket: bucket, logs: logs,
	}
	f.w = &LifecycleWorker{
		Buckets: &fakeBucketSource{
			buckets:  []LifecycleBucket{{Bucket: bucket, ID: pgtype.UUID{Bytes: uuid.New(), Valid: true}, State: state}},
			bindings: map[string][]CollectionBinding{bucket.BackendID + "/" + bucket.BucketName: {bind}},
		},
		Objects: &fakeObjIter{}, SoftDeleter: f.soft, Logger: zap.New(core), Now: time.Now,
		Noncurrent: &NoncurrentExpiry{
			Versions: f.src, Deleter: f.deleter, MigrationCopies: f.owed, Events: f.events, Quota: f.quota,
		},
	}
	return f
}

// expirable is a listed version of a fresh object at resource version rv.
func expirable(key string, rv, size int64) ExpirableVersion {
	return ExpirableVersion{
		Object: LifecycleObjectRow{
			ObjectID: uuid.NewV7(), Key: key, State: string(statemachine.StateAvailable), ResourceVersion: rv,
		},
		VersionID: uuid.NewV7(), SizeBytes: size,
	}
}

// Each listed version is deleted at its object's resource version, never
// past a governance retention, owing the migration's copies and announcing
// the delete on its transaction, then credited; the object rules' path is
// not taken for a bucket holding only a noncurrent rule.
func TestNoncurrentExpiryDeletesTheListedVersions(t *testing.T) {
	a, b := expirable("docs/a", 7, 10), expirable("docs/b", 9, 20)
	f := newNoncurrentFixture(openBucketState, "", a, b)
	before := time.Now()

	if err := f.w.tick(context.Background()); err != nil {
		t.Fatalf("tick: %v", err)
	}
	after := time.Now()
	if len(f.deleter.deleted) != 2 || f.deleter.deleted[0] != a.VersionID || f.deleter.deleted[1] != b.VersionID {
		t.Fatalf("deleted %v, want both listed versions", f.deleter.deleted)
	}
	if f.deleter.rvs[0] != a.Object.ResourceVersion || f.deleter.rvs[1] != b.Object.ResourceVersion {
		t.Errorf("deleted at %v, want each object's resource version", f.deleter.rvs)
	}
	if f.deleter.bypass {
		t.Error("an expiry bypassed a governance retention")
	}
	if f.src.keepNewest != noncurrentKeep || f.src.cutoff.Before(before.Add(-lifecycleTestWindow)) ||
		f.src.cutoff.After(after.Add(-lifecycleTestWindow)) {
		t.Errorf("listed with cutoff %v keeping %d, want the rule's window back keeping %d", f.src.cutoff, f.src.keepNewest, noncurrentKeep)
	}
	if len(f.owed.owed) != 2 || f.owed.owed[0] != a.Object.ObjectID {
		t.Errorf("owed migration copies for %v, want each object", f.owed.owed)
	}
	if len(f.events.events) != 2 {
		t.Fatalf("%d events, want one per delete", len(f.events.events))
	}
	e := f.events.events[0]
	if e.Type != eventtype.ObjectVersionDeleted || e.Payload[eventtype.PayloadVersionID] != a.VersionID.String() ||
		e.Payload[eventtype.PayloadSource] != versionDeleteSourceLifecycle || e.Payload[eventtype.PayloadKey] != "docs/a" {
		t.Errorf("event = %+v, want version_deleted naming the version, from the lifecycle", e)
	}
	if len(f.quota.credited) != 2 || f.quota.credited[0] != a.SizeBytes || f.quota.credited[1] != b.SizeBytes {
		t.Errorf("credited %v, want each version's bytes", f.quota.credited)
	}
	if f.soft.attempts != 0 {
		t.Errorf("a noncurrent rule soft-deleted %d objects", f.soft.attempts)
	}
	if n := f.logs.FilterMessage("expired noncurrent version").Len(); n != 2 {
		t.Errorf("%d expiry lines, want 2", n)
	}
}

// A version the delete refuses for what changed since the read — a lock, a
// restore that made it current, an object written since — is left for a
// later tick: logged, not credited, and failing nothing. Any other refusal
// fails the tick, and the versions after it are still tried.
func TestNoncurrentExpirySkipsWhatChangedAndReportsFailures(t *testing.T) {
	locked, current, moved, broken, fine :=
		expirable("docs/locked", 1, 1), expirable("docs/current", 1, 1), expirable("docs/moved", 1, 1),
		expirable("docs/broken", 1, 1), expirable("docs/fine", 1, 5)
	f := newNoncurrentFixture(openBucketState, "", locked, current, moved, broken, fine)
	storeDown := errors.New("store down")
	f.deleter.refuse = map[uuid.UUID]error{
		locked.VersionID: statemachine.ErrVersionLocked,
		moved.VersionID:  statemachine.ErrConflict,
		broken.VersionID: storeDown,
	}
	f.deleter.current = map[uuid.UUID]bool{current.VersionID: true}

	if err := f.w.tick(context.Background()); !errors.Is(err, storeDown) {
		t.Fatalf("tick = %v, want the one failure", err)
	}
	if len(f.deleter.deleted) != 1 || f.deleter.deleted[0] != fine.VersionID {
		t.Errorf("deleted %v, want only the version nothing refused", f.deleter.deleted)
	}
	if len(f.quota.credited) != 1 || f.quota.credited[0] != fine.SizeBytes {
		t.Errorf("credited %v, want the one deleted version", f.quota.credited)
	}
	if n := f.logs.FilterMessage("noncurrent version left for a later tick").Len(); n != 3 {
		t.Errorf("%d skip lines, want one each for the locked, current and moved versions", n)
	}
	if n := f.logs.FilterMessage("failed to expire noncurrent version").Len(); n != 1 {
		t.Errorf("%d failure lines, want 1", n)
	}
}

// The rule's match is evaluated against the object, as an expiration's is.
func TestNoncurrentExpiryMatchesTheObject(t *testing.T) {
	keep, drop := expirable("keep/a", 1, 1), expirable("tmp/a", 1, 1)
	f := newNoncurrentFixture(openBucketState, `key.startsWith("tmp/")`, keep, drop)
	f.w.CELEvaluator = cel.NewEvaluator()

	if err := f.w.tick(context.Background()); err != nil {
		t.Fatalf("tick: %v", err)
	}
	if len(f.deleter.deleted) != 1 || f.deleter.deleted[0] != drop.VersionID {
		t.Errorf("deleted %v, want only the matching object's version", f.deleter.deleted)
	}
}

// A noncurrent expiration deletes bytes, so a draining backend's bucket is
// deferred as DeleteObjectVersion refuses it there.
func TestNoncurrentExpiryAsksTheGateAsAWriteOfBytes(t *testing.T) {
	draining := bucketgate.State{Enabled: true, ReadOnly: true, ProvisionState: bucketgate.ProvisionReady}
	f := newNoncurrentFixture(draining, "", expirable("docs/a", 1, 1))

	if err := f.w.tick(context.Background()); err != nil {
		t.Fatalf("tick: %v", err)
	}
	if len(f.deleter.deleted) != 0 {
		t.Errorf("deleted %v on a draining backend", f.deleter.deleted)
	}
	if n := f.logs.FilterMessage(lineGateDeferred).Len(); n != 1 {
		t.Errorf("%d gate lines, want the bucket deferred once", n)
	}
}

// A rule with nothing wired to delete versions through fails the tick
// rather than going quiet; a disabled one is not run at all.
func TestNoncurrentExpiryUnwiredFailsTheTick(t *testing.T) {
	f := newNoncurrentFixture(openBucketState, "", expirable("docs/a", 1, 1))
	f.w.Noncurrent = nil
	if err := f.w.tick(context.Background()); !errors.Is(err, errNoNoncurrentExpiry) {
		t.Fatalf("tick = %v, want %v", err, errNoNoncurrentExpiry)
	}

	f = newNoncurrentFixture(openBucketState, "", expirable("docs/a", 1, 1))
	f.w.Noncurrent = nil
	f.bucket.LifecycleRules[0].Enabled = false
	if err := f.w.tick(context.Background()); err != nil {
		t.Fatalf("tick with the rule disabled = %v, want nothing run", err)
	}
}

// A failed listing fails the tick.
func TestNoncurrentExpiryReportsAListingFailure(t *testing.T) {
	f := newNoncurrentFixture(openBucketState, "")
	f.src.err = errors.New("store down")
	if err := f.w.tick(context.Background()); !errors.Is(err, f.src.err) {
		t.Fatalf("tick = %v, want %v", err, f.src.err)
	}
}
