//go:build integration

package components

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/decisionlog"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/replay"
	"github.com/oleg-tkachuk/paladin/backend/policies"
)

const (
	replayReader  = "tenant.user"
	permitReaders = `permit(principal, action == Action::"GetObject", resource) when { principal.roles.contains("tenant.user") };`
)

// replayEnv is a real engine whose decisions are recorded, and a runner over
// the record, both under row-level security.
type replayEnv struct {
	admin, pool *pgxpool.Pool
	engine      *cedar.Engine
	recorder    *decisionlog.Recorder
	runner      *replay.Runner
}

func newReplayEnv(t *testing.T, ctx context.Context, opts replay.Options) *replayEnv {
	t.Helper()
	admin := startPostgres(t)
	e := &replayEnv{admin: admin, pool: rlsPool(t, ctx, admin)}
	policies := cedar.NewPostgresStore(admin)
	e.engine = cedar.NewEngine(policies, 0)
	record := decisionlog.NewStore(e.pool)
	e.recorder = decisionlog.New(record, decisionlog.Options{Role: "api", SamplesPerGroup: 10, MaxGroupsPerTenant: 2000}, zap.NewNop())
	e.engine.SetRecorder(e.recorder)
	e.recorder.Start()
	e.runner = replay.NewRunner(e.engine, policies, record, opts, zap.NewNop())
	return e
}

// ask has the engine decide, and record, a read of key by subject.
func (e *replayEnv) ask(t *testing.T, ctx context.Context, tenant uuid.UUID, subject, collection, key string, tags map[string]string) bool {
	t.Helper()
	d, err := e.engine.IsAuthorized(ctx,
		&cedar.Principal{Subject: subject, TenantID: tenant, Kind: "user", Roles: []string{replayReader}},
		cedar.ActionGetObject,
		&cedar.Resource{TenantID: tenant, Collection: collection, Key: key, Tags: tags},
		cedar.RequestContext{})
	require.NoError(t, err)
	return d == cedar.DecisionAllow
}

func (e *replayEnv) run(t *testing.T, ctx context.Context, req replay.Request) *replay.Report {
	t.Helper()
	req.To = time.Now()
	req.From = req.To.Add(-2 * time.Hour)
	report, err := e.runner.Run(ctx, req)
	require.NoError(t, err)
	assert.Zero(t, report.Coverage.InputsUnfaithful)
	return report
}

func TestPolicyReplay(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newReplayEnv(t, ctx, replay.Options{MaxInputs: 1000, MaxConcurrent: 1})
	a, _ := mkTenant(t, ctx, e.admin, "shared")
	b, _ := mkTenant(t, ctx, e.admin, "shared")
	seedBucketRow(t, ctx, e.admin)
	for _, tenant := range []uuid.UUID{a, b} {
		seedCollectionFor(t, ctx, e.admin, tenant, "docs")
		mustExec(t, ctx, e.admin, `UPDATE tenants SET inherited_cedar_policy = $2 WHERE id = $1`, tenant, permitReaders)
	}
	seedCollectionFor(t, ctx, e.admin, a, "gone")

	for i := range 200 {
		require.True(t, e.ask(t, ctx, a, "busy", "docs", fmt.Sprintf("k%d", i), nil))
	}
	require.True(t, e.ask(t, ctx, a, "rare", "docs", "secret", map[string]string{"class": "x"}))
	require.True(t, e.ask(t, ctx, a, "rare", "gone", "k", nil))
	require.True(t, e.ask(t, ctx, b, "other", "docs", "k", nil))
	e.recorder.Close()
	mustExec(t, ctx, e.admin, `DELETE FROM collections WHERE tenant_id = $1 AND name = 'gone'`, a)

	tenantA := replay.Request{Layer: cedar.LayerTenant, TenantID: a}
	with := func(r replay.Request, text string) replay.Request { r.Candidate = text; return r }

	t.Run("an unchanged policy changes nothing", func(t *testing.T) {
		got := e.run(t, ctx, with(tenantA, permitReaders))
		assert.Empty(t, got.Changes)
		c := got.Coverage
		assert.EqualValues(t, 202, c.Calls, "tenant b's calls are not among them")
		assert.Equal(t, 3, c.Groups)
		assert.Equal(t, 1, c.GroupsWithoutCollection)
		assert.Equal(t, 1, c.GroupsNotReplayed)
		assert.NotNil(t, c.RecordedFrom)
		assert.GreaterOrEqual(t, c.HoursWithoutRecording, 1)
	})
	t.Run("a removed permit denies its callers", func(t *testing.T) {
		got := e.run(t, ctx, with(tenantA, ""))
		require.Len(t, got.Changes, 2)
		busy, rare := got.Changes[0], got.Changes[1]
		assert.Equal(t, "busy", busy.Principal)
		assert.EqualValues(t, 200, busy.Calls)
		assert.Equal(t, busy.Replayed, busy.Changed)
		assert.Len(t, busy.Examples, 3)
		assert.Equal(t, "rare", rare.Principal)
		assert.False(t, rare.Allowed)
		require.Len(t, rare.DecidedBy, 1)
		assert.True(t, rare.DecidedBy[0].Stored)
		assert.Contains(t, rare.DecidedBy[0].Text, replayReader)
	})
	t.Run("a tag forbid reaches only the calls that had it", func(t *testing.T) {
		got := e.run(t, ctx, replay.Request{
			Layer: cedar.LayerCollection, TenantID: a, Collection: "docs",
			Candidate: `forbid(principal, action, resource) when { resource has tags && resource.tags.contains("class") };`,
		})
		require.Len(t, got.Changes, 1)
		assert.Equal(t, "rare", got.Changes[0].Principal)
		assert.Equal(t, "secret", got.Changes[0].Examples[0].Request.Resource.Key)
		assert.True(t, got.Coverage.FiltersListings)
	})
	t.Run("a bucket's layer reaches every tenant in it", func(t *testing.T) {
		got := e.run(t, ctx, replay.Request{
			Layer: cedar.LayerBucket, Backend: actingBackendName, Bucket: actingBucketName,
			Candidate: "forbid(principal, action, resource);",
		})
		tenants := map[uuid.UUID]bool{}
		for _, c := range got.Changes {
			tenants[c.TenantID] = true
			assert.Equal(t, "storageBackends/"+actingBackendName+"/buckets/"+actingBucketName, c.DecidedBy[0].BucketName)
		}
		assert.Equal(t, map[uuid.UUID]bool{a: true, b: true}, tenants)
	})
	t.Run("no such layer", func(t *testing.T) {
		for _, req := range []replay.Request{
			{Layer: cedar.LayerTenant, TenantID: uuid.New()},
			{Layer: cedar.LayerCollection, TenantID: a, Collection: "gone"},
			{Layer: cedar.LayerBucket, Backend: actingBackendName, Bucket: "nope"},
		} {
			req.To = time.Now()
			_, err := e.runner.Run(ctx, req)
			require.ErrorIs(t, err, replay.ErrNoLayer)
		}
	})
	t.Run("a refused call that would be let in", func(t *testing.T) {
		mustExec(t, ctx, e.admin, `UPDATE tenants SET inherited_cedar_policy = '' WHERE id = $1`, b)
		got := e.run(t, ctx, replay.Request{Layer: cedar.LayerTenant, TenantID: b, Candidate: permitReaders})
		require.Len(t, got.Changes, 1)
		assert.True(t, got.Changes[0].Allowed)
		assert.Equal(t, "other", got.Changes[0].Principal)
	})
	t.Run("it writes nothing", func(t *testing.T) {
		assertCount(ctx, t, e.admin, `SELECT count(*) FROM audit_log`, 0)
		assertCount(ctx, t, e.admin, `SELECT sum(calls)::int FROM authz_decision_groups`, 203)
	})
}

// With fewer inputs allowed than recorded, every group still gets its share.
func TestPolicyReplaySharesItsInputs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newReplayEnv(t, ctx, replay.Options{MaxInputs: 8, MaxConcurrent: 1})
	tenant, _ := mkTenant(t, ctx, e.admin, "shared")
	mustExec(t, ctx, e.admin, `UPDATE tenants SET inherited_cedar_policy = $2 WHERE id = $1`, tenant, permitReaders)
	for i := range 30 {
		e.ask(t, ctx, tenant, "busy", "", fmt.Sprintf("k%d", i), nil)
	}
	e.ask(t, ctx, tenant, "rare", "", "k", nil)
	e.recorder.Close()

	got := e.run(t, ctx, replay.Request{Layer: cedar.LayerTenant, TenantID: tenant})
	require.Len(t, got.Changes, 2)
	assert.Equal(t, 8, got.Coverage.InputsReplayed)
	assert.Equal(t, 7, got.Changes[0].Replayed, "what the rare one leaves goes to the busy one")
	assert.Equal(t, 1, got.Changes[1].Replayed)
}

// One call by a rare principal is reported beside a principal making ten
// thousand in the same window.
func TestPolicyReplayReportsARareCallerBesideABusyOne(t *testing.T) {
	t.Parallel()
	const busyCalls = 10_000
	ctx := context.Background()
	e := newReplayEnv(t, ctx, replay.Options{MaxInputs: 1000, MaxConcurrent: 1})
	tenant, _ := mkTenant(t, ctx, e.admin, "shared")
	mustExec(t, ctx, e.admin, `UPDATE tenants SET inherited_cedar_policy = $2 WHERE id = $1`, tenant, permitReaders)
	for i := range busyCalls {
		e.ask(t, ctx, tenant, "busy", "", fmt.Sprintf("k%d", i), nil)
	}
	e.ask(t, ctx, tenant, "rare", "", "k", nil)
	e.recorder.Close()

	got := e.run(t, ctx, replay.Request{Layer: cedar.LayerTenant, TenantID: tenant})
	calls := map[string]int64{}
	for _, c := range got.Changes {
		calls[c.Principal] = c.Calls
	}
	assert.Equal(t, map[string]int64{"busy": busyCalls, "rare": 1}, calls)
}

// Taking the read permit out of the policy a tenant gets at creation reports
// each principal that read an object as newly denied, down to that permit.
func TestPolicyReplayOfTheDefaultPolicyWithoutItsReadPermit(t *testing.T) {
	t.Parallel()
	const permitEnd = ");"
	ctx := context.Background()
	e := newReplayEnv(t, ctx, replay.Options{MaxInputs: 1000, MaxConcurrent: 1})
	tenant, _ := mkTenant(t, ctx, e.admin, "shared")
	var slug string
	require.NoError(t, e.admin.QueryRow(ctx, `SELECT slug FROM tenants WHERE id = $1`, tenant).Scan(&slug))
	stored := strings.ReplaceAll(policies.DefaultTenantPolicy, policies.TenantPlaceholder, slug)
	mustExec(t, ctx, e.admin, `UPDATE tenants SET inherited_cedar_policy = $2 WHERE id = $1`, tenant, stored)
	// The read permit is the policy's first statement.
	start := strings.Index(stored, "permit")
	end := start + strings.Index(stored[start:], permitEnd) + len(permitEnd)
	require.Contains(t, stored[start:end], cedar.ActionGetObject.String())

	readers := []string{"alice", "bob"}
	for _, reader := range readers {
		require.True(t, e.ask(t, ctx, tenant, reader, "", "k", nil))
	}
	e.recorder.Close()

	got := e.run(t, ctx, replay.Request{Layer: cedar.LayerTenant, TenantID: tenant, Candidate: stored[:start] + stored[end:]})
	var denied []string
	for _, c := range got.Changes {
		denied = append(denied, c.Principal)
		assert.False(t, c.Allowed)
		require.Len(t, c.DecidedBy, 1)
		assert.True(t, c.DecidedBy[0].Stored)
		assert.Equal(t, cedar.LayerTenant, c.DecidedBy[0].Layer)
		assert.Contains(t, c.DecidedBy[0].Text, cedar.ActionGetObject.String())
	}
	assert.ElementsMatch(t, readers, denied)
}

// An hour in which a role did not record is counted, and only that hour.
func TestPolicyReplayCountsAnHourWithoutRecording(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newReplayEnv(t, ctx, replay.Options{MaxInputs: 10, MaxConcurrent: 1})
	tenant, _ := mkTenant(t, ctx, e.admin, "shared")
	record := decisionlog.NewStore(e.pool)
	// Whole hours over for long enough that the clock turning does not matter.
	to := time.Now().UTC().Truncate(time.Hour).Add(-time.Hour)
	beat := func(hoursBefore int) {
		at := to.Add(-time.Duration(hoursBefore) * time.Hour)
		require.NoError(t, record.WriteHeartbeat(ctx, decisionLogRole, at, at.Add(time.Minute), 0))
	}
	missed := func() int {
		report, err := e.runner.Run(ctx, replay.Request{
			Layer: cedar.LayerTenant, TenantID: tenant, From: to.Add(-3 * time.Hour), To: to,
		})
		require.NoError(t, err)
		return report.Coverage.HoursWithoutRecording
	}
	beat(3)
	beat(1)
	assert.Equal(t, 1, missed(), "recording was off for the hour in between")
	beat(2)
	assert.Zero(t, missed())
}

// A recorder with no room, or no database, answers for nothing: the engine
// decides as it does with none, and a replay says what was not recorded.
func TestDecisionsDoNotDependOnTheRecorder(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newReplayEnv(t, ctx, replay.Options{MaxInputs: 100, MaxConcurrent: 1})
	e.recorder.Close()
	tenant, _ := mkTenant(t, ctx, e.admin, "shared")
	mustExec(t, ctx, e.admin, `UPDATE tenants SET inherited_cedar_policy = $2 WHERE id = $1`, tenant,
		permitReaders+` forbid(principal, action, resource) when { resource has key && resource.key like "secret*" };`)
	dead, err := pgxpool.New(ctx, "postgres://nobody@127.0.0.1:1/none?sslmode=disable")
	require.NoError(t, err)
	t.Cleanup(dead.Close)

	asked := []struct{ subject, key string }{{"a", "k"}, {"a", "secret-1"}, {"b", "k"}, {"b", "secret-2"}}
	decide := func(recorder *decisionlog.Recorder) (out []bool) {
		e.engine.SetRecorder(recorder)
		recorder.Start()
		for _, q := range asked {
			out = append(out, e.ask(t, ctx, tenant, q.subject, "", q.key, nil))
		}
		recorder.Close()
		return out
	}
	with := func(pool *pgxpool.Pool, groups int) *decisionlog.Recorder {
		return decisionlog.New(decisionlog.NewStore(pool), decisionlog.Options{
			Role: decisionLogRole, SamplesPerGroup: 1, MaxGroupsPerTenant: groups,
		}, zap.NewNop())
	}
	want := []bool{true, false, true, false}
	assert.Equal(t, want, decide(with(dead, len(asked))), "with an unreachable database")
	assert.Equal(t, want, decide(with(e.pool, 1)), "with room for one group")

	got := e.run(t, ctx, replay.Request{Layer: cedar.LayerTenant, TenantID: tenant, Candidate: permitReaders})
	assert.EqualValues(t, len(asked)-1, got.Coverage.CallsNotRecorded)
}

// The spec's bound: 100 000 inputs within 20 s on one vCPU.
func BenchmarkPolicyReplay(b *testing.B) {
	ctx := context.Background()
	pool := startPostgres(b)
	tenant := uuid.New()
	exec := func(q string, args ...any) {
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			b.Fatal(err)
		}
	}
	exec(`INSERT INTO tenants (id, slug, display_name, inherited_cedar_policy) VALUES ($1, 'bench', 'bench', $2)`, tenant, permitReaders)
	input, err := decisionlog.EncodeInput(&cedar.DecisionRequest{
		Principal: cedar.Principal{Subject: "u", TenantID: tenant, Kind: "user", Roles: []string{replayReader}},
		Action:    cedar.ActionGetObject,
		Resource:  cedar.Resource{TenantID: tenant, Key: "k", Tags: map[string]string{"a": "1", "b": "2"}},
		Context:   cedar.RequestContext{Now: time.Now().UTC(), IP: "192.0.2.1"},
	})
	if err != nil {
		b.Fatal(err)
	}
	exec(`INSERT INTO authz_decision_groups SELECT $1, date_trunc('hour', now()), '', 'u' || n, 'GetObject', true, 5000 FROM generate_series(1, 20) n`, tenant)
	exec(`INSERT INTO authz_decision_inputs SELECT gen_random_uuid(), $1, '', 'u' || (n % 20 + 1), 'GetObject', true, false,
	      now() - n * interval '1 millisecond', now(), 1, decode(repeat('00', 32), 'hex'), 1, $2::jsonb FROM generate_series(1, 100000) n`, tenant, string(input))
	exec(`ANALYZE authz_decision_inputs`)
	policies := cedar.NewPostgresStore(pool)
	r := replay.NewRunner(cedar.NewEngine(policies, 0), policies, decisionlog.NewStore(pool), replay.Options{MaxInputs: 100_000, MaxConcurrent: 1}, zap.NewNop())
	for b.Loop() {
		report, err := r.Run(ctx, replay.Request{Layer: cedar.LayerTenant, TenantID: tenant, From: time.Now().Add(-2 * time.Hour), To: time.Now()})
		if err != nil {
			b.Fatal(err)
		}
		if report.Coverage.InputsReplayed != 100_000 {
			b.Fatalf("replayed %d", report.Coverage.InputsReplayed)
		}
	}
}
