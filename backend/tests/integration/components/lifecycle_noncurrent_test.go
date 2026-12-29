//go:build integration

package components

import (
	"encoding/json"
	"testing"
	"time"
	"uuid"

	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/api/admin/v1/admindomain"
	"github.com/oleg-tkachuk/paladin/backend/internal/eventtype"
	"github.com/oleg-tkachuk/paladin/backend/internal/statemachine"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/sqlc"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
)

// noncurrentRuleAge is how long the test rule lets a version stay
// noncurrent; the versions it expires were made noncurrent twice as long ago.
const noncurrentRuleAge = 24 * time.Hour

// setNoncurrentRule gives the fixture's bucket one rule expiring versions
// noncurrent for noncurrentRuleAge, keeping keepNewest.
func (v versionedFixture) setNoncurrentRule(t *testing.T, keepNewest uint32) {
	t.Helper()
	rules, err := json.Marshal([]admindomain.LifecycleRule{{
		ID: "old-versions", Enabled: true,
		NoncurrentExpiration: &admindomain.LifecycleNoncurrentExpiration{After: noncurrentRuleAge, KeepNewest: keepNewest},
	}})
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, v.ctx, v.pool, `UPDATE buckets SET lifecycle_rules = $2, provision_state = 'ready' WHERE name = $1`, v.f.bucket, rules)
}

// lifecycleWorker is the lifecycle worker as the app wires it.
func (v versionedFixture) lifecycleWorker() *worker.LifecycleWorker {
	q := sqlc.New(v.pool)
	iter := adapters.NewLifecycleObjectIter(q)
	sm := statemachine.New(v.pool)
	return &worker.LifecycleWorker{
		Buckets: adapters.NewLifecycleSource(q), Objects: iter, SoftDeleter: sm,
		Events: worker.NewEventRecorder(zap.NewNop()),
		Noncurrent: &worker.NoncurrentExpiry{
			Versions: iter, Deleter: sm, MigrationCopies: adapters.NewObjectRepo(q, v.pool),
			Events: worker.NewEventRecorder(zap.NewNop()), Quota: adapters.NewQuotaRepoV2(q, v.pool),
		},
		Now: time.Now,
	}
}

// A noncurrent expiration deletes the versions noncurrent past its age,
// keeping the newest ones it keeps and any under a lock, and announces each
// delete and owes its key; the current version and a recent noncurrent one
// stay.
func TestLifecycleExpiresNoncurrentVersions(t *testing.T) {
	t.Parallel()
	v := seedVersionedFixture(t)
	objectID := uploadThrough(t, v.ctx, v.h, v.f, []byte("v1")).Object.ObjectID
	for _, body := range []string{"v2", "v3", "v4", "v5"} {
		uploadThrough(t, v.ctx, v.h, v.f, []byte(body))
	}
	versions := objectVersions(t, v.ctx, v.pool, objectID)
	if len(versions) != 5 {
		t.Fatalf("versions = %+v, want five", versions)
	}
	v1, v2, v3, v4, current := versions[0], versions[1], versions[2], versions[3], versions[4]
	// v4 became noncurrent just now; the others long ago.
	mustExec(t, v.ctx, v.pool, `UPDATE object_versions SET noncurrent_since = now() - $2::interval
		WHERE id = ANY($1)`, []uuid.UUID{v1.id, v2.id, v3.id}, (2 * noncurrentRuleAge).String())
	mustExec(t, v.ctx, v.pool, `INSERT INTO object_locks (tenant_id, version_id, mode, retain_until, legal_hold)
		VALUES ($1, $2, 'COMPLIANCE', now() + interval '1 day', false)`, v.f.tenantID, v1.id)
	// Keeping one: v4 is the newest noncurrent and is kept; v3, v2 and v1 are
	// past the age, and v1 is locked.
	v.setNoncurrentRule(t, 1)

	if err := v.lifecycleWorker().Tick(v.ctx); err != nil {
		t.Fatalf("tick: %v", err)
	}
	left := map[uuid.UUID]bool{}
	for _, r := range objectVersions(t, v.ctx, v.pool, objectID) {
		left[r.id] = true
	}
	for name, tc := range map[string]struct {
		id   uuid.UUID
		stay bool
	}{
		"the locked version": {v1.id, true}, "an old version": {v2.id, false}, "another old version": {v3.id, false},
		"the newest noncurrent version": {v4.id, true}, "the current version": {current.id, true},
	} {
		if left[tc.id] != tc.stay {
			t.Errorf("%s left = %v, want %v", name, left[tc.id], tc.stay)
		}
	}
	if n := v.events(t, eventtype.ObjectVersionDeleted); n != 2 {
		t.Errorf("%d %s events, want one per expired version", n, eventtype.ObjectVersionDeleted)
	}
	var owed int
	if err := v.pool.QueryRow(v.ctx, `SELECT count(*) FROM pending_purges WHERE storage_key = ANY($1) AND version_bytes`,
		[]string{v2.storageKey, v3.storageKey}).Scan(&owed); err != nil {
		t.Fatal(err)
	}
	if owed != 2 {
		t.Errorf("%d purge debts for the expired versions' bytes, want 2", owed)
	}

	// A second tick finds nothing more to expire.
	if err := v.lifecycleWorker().Tick(v.ctx); err != nil {
		t.Fatalf("second tick: %v", err)
	}
	if n := v.events(t, eventtype.ObjectVersionDeleted); n != 2 {
		t.Errorf("a second tick announced more deletes: %d events", n)
	}
}
