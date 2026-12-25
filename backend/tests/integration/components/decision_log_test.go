//go:build integration

package components

import (
	"context"
	"fmt"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/auth"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/cedar"
	"github.com/oleg-tkachuk/paladin/backend/internal/policy/decisionlog"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
)

const decisionLogRole = "api"

func recordedDecision(tenant uuid.UUID, key string, at time.Time) *cedar.RecordedDecision {
	return &cedar.RecordedDecision{
		Request: cedar.DecisionRequest{
			Principal: cedar.Principal{Subject: "u", TenantID: tenant, Kind: "user", Roles: []string{"tenant.user"}},
			Action:    cedar.ActionGetObject,
			Resource:  cedar.Resource{TenantID: tenant, Collection: "docs", Key: key, Tags: map[string]string{"t": "v"}},
			Context:   cedar.RequestContext{Now: at, IP: "192.0.2.1"},
		},
		Allowed:    true,
		PolicyHash: [32]byte{1},
	}
}

// record has a recorder on pool see ds and write them.
func record(pool *pgxpool.Pool, maxGroups int, ds ...*cedar.RecordedDecision) {
	r := decisionlog.New(decisionlog.NewStore(pool), decisionlog.Options{
		Role: decisionLogRole, SamplesPerGroup: 10, MaxGroupsPerTenant: maxGroups,
	}, zap.NewNop())
	r.Start()
	for _, d := range ds {
		r.RecordDecision(d)
	}
	r.Close()
}

func TestDecisionLogWritesUnderRowLevelSecurity(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	admin := startPostgres(t)
	a, _ := mkTenant(t, ctx, admin, "shared")
	b, _ := mkTenant(t, ctx, admin, "shared")
	pool := rlsPool(t, ctx, admin)
	// One hour for both recorders below, whatever the clock does.
	now := time.Now().UTC().Truncate(time.Hour)

	first := recordedDecision(a, "k", now)
	other := recordedDecision(a, "k", now)
	other.Request.Principal.Subject = "past the cap"
	record(pool, 1, first, first, other, recordedDecision(b, "k", now))
	// Another replica adds to the same row. A key jsonb cannot hold loses its
	// sample and no count.
	record(pool, 1, recordedDecision(a, "k\x00", now), recordedDecision(a, "k2", now))

	assertCount(ctx, t, admin, `SELECT count(*) FROM authz_decision_groups`, 2)
	var calls, notRecorded int64
	require.NoError(t, admin.QueryRow(ctx,
		`SELECT calls FROM authz_decision_groups WHERE tenant_id = $1`, a).Scan(&calls))
	assert.EqualValues(t, 4, calls)
	require.NoError(t, admin.QueryRow(ctx,
		`SELECT not_recorded FROM authz_recorder_coverage WHERE tenant_id = $1`, a).Scan(&notRecorded))
	assert.EqualValues(t, 1, notRecorded)
	assertCount(ctx, t, admin,
		`SELECT count(DISTINCT role) FROM authz_recorder_coverage WHERE tenant_id IS NULL`, 1)

	var raw []byte
	require.NoError(t, admin.QueryRow(ctx,
		`SELECT input FROM authz_decision_inputs WHERE tenant_id = $1 AND calls = 2`, a).Scan(&raw))
	got, err := decisionlog.DecodeInput(raw)
	require.NoError(t, err)
	assert.Equal(t, first.Request, got)

	// Each tenant sees its own rows and the roles' heartbeats.
	for _, table := range []string{"authz_decision_groups", "authz_decision_inputs", "authz_recorder_coverage"} {
		var foreign int
		require.NoError(t, pool.QueryRow(auth.WithActingTenant(ctx, b),
			`SELECT count(*) FROM `+table+` WHERE tenant_id <> $1`, b).Scan(&foreign))
		assert.Zero(t, foreign, table)
	}

	// Purging a tenant leaves none of its rows, and one gone before its
	// window was written costs the others nothing: their replays miss no call.
	mustExec(t, ctx, admin, `DELETE FROM tenants WHERE id = $1`, a)
	record(pool, 1, recordedDecision(a, "k", now), recordedDecision(b, "k", now))
	assertCount(ctx, t, admin, fmt.Sprintf(`SELECT (SELECT count(*) FROM authz_decision_groups WHERE tenant_id = '%[1]s')
		+ (SELECT count(*) FROM authz_decision_inputs WHERE tenant_id = '%[1]s')
		+ (SELECT count(*) FROM authz_recorder_coverage WHERE tenant_id = '%[1]s')`, a), 0)
	require.NoError(t, admin.QueryRow(ctx,
		`SELECT calls FROM authz_decision_groups WHERE tenant_id = $1`, b).Scan(&calls))
	assert.EqualValues(t, 2, calls)
	require.NoError(t, admin.QueryRow(ctx,
		`SELECT sum(not_recorded) FROM authz_recorder_coverage WHERE tenant_id IS NULL`).Scan(&notRecorded))
	assert.Zero(t, notRecorded)
}

func TestDecisionLogRetention(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	pool := startPostgres(t)
	tenant, _ := mkTenant(t, ctx, pool, "shared")
	now := time.Now().UTC()
	const retention = 14 * 24 * time.Hour
	record(pool, 10, recordedDecision(tenant, "new", now))
	record(pool, 10, recordedDecision(tenant, "old", now.Add(-retention-2*time.Hour)))
	record(pool, 10, recordedDecision(tenant, "older", now.Add(-retention-72*time.Hour)))

	m := &worker.PartitionMaintainer{DB: pool, Logger: zap.NewNop()}
	for table, key := range map[string]string{
		"authz_decision_groups": "hour", "authz_decision_inputs": "first_at", "authz_recorder_coverage": "hour",
	} {
		m.Specs = append(m.Specs, worker.PartitionSpec{
			Table: table, Period: worker.PeriodDaily, Retention: retention, Ahead: 8, PartitionKey: key,
		})
	}
	require.NoError(t, m.RunOnce(ctx))
	_, err := decisionlog.NewStore(pool).PurgeOlderThan(ctx, now.Add(-retention))
	require.NoError(t, err)

	assertCount(ctx, t, pool, `SELECT count(*) FROM authz_decision_groups`, 1)
	assertCount(ctx, t, pool, `SELECT count(*) FROM authz_decision_inputs WHERE input->'resource'->>'key' = 'new'`, 1)
	assertCount(ctx, t, pool, `SELECT count(*) FROM authz_decision_inputs`, 1)
	assertCount(ctx, t, pool,
		`SELECT count(*) FROM authz_decision_inputs WHERE tableoid::regclass::text = 'authz_decision_inputs_default'`, 0)
}

// An unreachable database costs the decisions, never the caller.
func TestDecisionLogOutlivesTheDatabase(t *testing.T) {
	t.Parallel()
	pool, err := pgxpool.New(context.Background(), "postgres://nobody@127.0.0.1:1/none?sslmode=disable")
	require.NoError(t, err)
	defer pool.Close()
	start := time.Now()
	record(pool, 10, recordedDecision(uuid.New(), "k", start))
	assert.Less(t, time.Since(start), 20*time.Second)
}
