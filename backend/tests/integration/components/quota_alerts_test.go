//go:build integration

package components

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/eventtype"
	"github.com/oleg-tkachuk/paladin/backend/internal/store/postgres/adapters"
	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
)

// alertCap is the cap the tests set; usage is then its percent times ten.
const alertCap = 1000

// The usage column behind each cap.
var usageColumns = map[string]string{
	"max_total_bytes":     "usage_total_bytes",
	"max_object_count":    "usage_object_count",
	"max_bytes_per_day":   "usage_bytes_today",
	"max_objects_per_day": "usage_objects_today",
}

type alertFixture struct {
	ctx  context.Context
	pool *pgxpool.Pool
	f    fixture
	// table and id are the quota under test.
	table string
	id    uuid.UUID
	seen  map[uuid.UUID]bool
}

// seedAlertQuota gives the fixture's tenant, or its bucket, a quota with one
// cap set.
func seedAlertQuota(t *testing.T, scope, quotaCap string) *alertFixture {
	t.Helper()
	a := &alertFixture{ctx: t.Context(), pool: startPostgres(t), id: uuid.New(), seen: map[uuid.UUID]bool{}}
	a.f = seedFixture(t, a.ctx, a.pool)
	if scope == eventtype.QuotaScopeBucket {
		a.table = "bucket_quotas"
		mustExec(t, a.ctx, a.pool, `INSERT INTO bucket_quotas (id, bucket_id, `+quotaCap+`)
			SELECT $1, id, $3 FROM buckets WHERE name = $2`, a.id, a.f.bucket, alertCap)
	} else {
		a.table = "quotas"
		mustExec(t, a.ctx, a.pool, `INSERT INTO quotas (id, tenant_id, `+quotaCap+`) VALUES ($1, $2, $3)`, a.id, a.f.tenantID, alertCap)
	}
	return a
}

func (a *alertFixture) set(t *testing.T, column string, value any) {
	t.Helper()
	mustExec(t, a.ctx, a.pool, `UPDATE `+a.table+` SET `+column+` = $2 WHERE id = $1`, a.id, value)
}

func (a *alertFixture) alerter() *worker.QuotaAlerter {
	return &worker.QuotaAlerter{
		Store:      adapters.NewQuotaAlertRepo(a.pool),
		Events:     worker.NewEventRecorder(zap.NewNop()),
		Thresholds: []int{80, 90, 100},
	}
}

// tick runs one check and returns the thresholds it announced.
func (a *alertFixture) tick(t *testing.T) []int {
	t.Helper()
	if err := a.alerter().Tick(a.ctx); err != nil {
		t.Fatalf("tick: %v", err)
	}
	return a.fresh(t)
}

// fresh returns the thresholds of the events recorded since the last call,
// failing on one sent to anyone but the fixture's tenant.
func (a *alertFixture) fresh(t *testing.T) []int {
	t.Helper()
	rows, err := a.pool.Query(a.ctx, `SELECT id, tenant_id, event_payload FROM event_outbox
		WHERE event_type = $1 ORDER BY created_at, id`, eventtype.QuotaThresholdReached)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []int{}
	for rows.Next() {
		var id, tenant uuid.UUID
		var raw []byte
		if err := rows.Scan(&id, &tenant, &raw); err != nil {
			t.Fatal(err)
		}
		if a.seen[id] {
			continue
		}
		a.seen[id] = true
		if tenant != a.f.tenantID {
			t.Errorf("event sent to tenant %s, want %s", tenant, a.f.tenantID)
		}
		var evt struct {
			Payload struct {
				Threshold int `json:"threshold_percent"`
			} `json:"payload"`
		}
		if err := json.Unmarshal(raw, &evt); err != nil {
			t.Fatal(err)
		}
		out = append(out, evt.Payload.Threshold)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// at sets usage to percent of the cap, checks once and compares what was
// announced.
func (a *alertFixture) at(t *testing.T, quotaCap string, percent int, want ...int) {
	t.Helper()
	a.set(t, usageColumns[quotaCap], percent*alertCap/100)
	if got := a.tick(t); !slices.Equal(got, want) {
		t.Errorf("at %d%%: announced %v, want %v", percent, got, want)
	}
}

// Each cap of each scope announces each threshold once, however often it is
// checked, and only to the quota's tenant or the bucket's owner.
func TestQuotaAlertsAnnounceEachThresholdOnce(t *testing.T) {
	t.Parallel()
	for _, scope := range []string{eventtype.QuotaScopeTenant, eventtype.QuotaScopeBucket} {
		for quotaCap := range usageColumns {
			t.Run(scope+"/"+quotaCap, func(t *testing.T) {
				t.Parallel()
				a := seedAlertQuota(t, scope, quotaCap)
				// Another tenant, which must hear nothing (fresh checks).
				seedFixture(t, a.ctx, a.pool)
				a.at(t, quotaCap, 79)
				a.at(t, quotaCap, 80, 80)
				a.at(t, quotaCap, 80)
				a.at(t, quotaCap, 90, 90)
				a.at(t, quotaCap, 100, 100)
				a.at(t, quotaCap, 110)
			})
		}
	}
}

func TestQuotaAlertsFollowUsage(t *testing.T) {
	t.Parallel()
	const stored = "max_total_bytes"
	t.Run("a jump is one event", func(t *testing.T) {
		t.Parallel()
		a := seedAlertQuota(t, eventtype.QuotaScopeTenant, stored)
		a.at(t, stored, 100, 100)
	})
	t.Run("hovering is announced once, a real fall again", func(t *testing.T) {
		t.Parallel()
		a := seedAlertQuota(t, eventtype.QuotaScopeTenant, stored)
		a.at(t, stored, 81, 80)
		a.at(t, stored, 78)
		a.at(t, stored, 81)
		a.at(t, stored, 75)
		a.at(t, stored, 80, 80)
	})
	t.Run("changing the cap", func(t *testing.T) {
		t.Parallel()
		a := seedAlertQuota(t, eventtype.QuotaScopeTenant, stored)
		a.at(t, stored, 50)
		a.set(t, stored, alertCap/2)
		if got := a.tick(t); !slices.Equal(got, []int{100}) {
			t.Errorf("lowered cap announced %v, want [100]", got)
		}
		a.set(t, stored, alertCap)
		if got := a.tick(t); len(got) != 0 {
			t.Errorf("raised cap announced %v, want nothing", got)
		}
		a.at(t, stored, 80, 80)
	})
	t.Run("no cap and a cap of zero", func(t *testing.T) {
		t.Parallel()
		a := seedAlertQuota(t, eventtype.QuotaScopeTenant, stored)
		a.at(t, stored, 100, 100)
		for _, none := range []any{nil, 0} {
			a.set(t, stored, none)
			if got := a.tick(t); len(got) != 0 {
				t.Errorf("cap %v announced %v, want nothing", none, got)
			}
			if n := a.alerts(t); n != 0 {
				t.Errorf("cap %v left %d alert rows, want none", none, n)
			}
		}
	})
	t.Run("usage near the largest cap", func(t *testing.T) {
		t.Parallel()
		const largest = int64(1<<63 - 1)
		a := seedAlertQuota(t, eventtype.QuotaScopeTenant, stored)
		a.set(t, stored, largest)
		a.set(t, usageColumns[stored], largest)
		if got := a.tick(t); !slices.Equal(got, []int{100}) {
			t.Errorf("announced %v, want [100]", got)
		}
	})
}

// A per-day cap is announced afresh each UTC day, and a counter still holding
// an earlier day's usage announces nothing.
func TestQuotaAlertsStartEachDayAfresh(t *testing.T) {
	t.Parallel()
	const daily = "max_bytes_per_day"
	a := seedAlertQuota(t, eventtype.QuotaScopeTenant, daily)
	a.at(t, daily, 90, 90)
	// What was announced, and the counter's stamp, are now yesterday's.
	mustExec(t, a.ctx, a.pool, `UPDATE quota_alerts SET day = day - 1`)
	mustExec(t, a.ctx, a.pool, `UPDATE quotas SET last_reset_at = last_reset_at - interval '1 day'`)
	if got := a.tick(t); len(got) != 0 {
		t.Errorf("yesterday's counter announced %v, want nothing", got)
	}
	mustExec(t, a.ctx, a.pool, `UPDATE quotas SET last_reset_at = now()`)
	a.at(t, daily, 80, 80)
}

// An event that cannot be recorded leaves no trace, so the next check sends
// it.
func TestQuotaAlertsRetryAnUnrecordedEvent(t *testing.T) {
	t.Parallel()
	const stored = "max_total_bytes"
	a := seedAlertQuota(t, eventtype.QuotaScopeTenant, stored)
	a.set(t, usageColumns[stored], alertCap)
	broken := a.alerter()
	broken.Events = failingProducer{}
	if err := broken.Tick(a.ctx); err == nil {
		t.Fatal("tick with a failing recorder succeeded")
	}
	if n := a.alerts(t); n != 0 {
		t.Errorf("%d alert rows after a failed event, want none", n)
	}
	if got := a.tick(t); !slices.Equal(got, []int{100}) {
		t.Errorf("next tick announced %v, want [100]", got)
	}
}

// Two workers on the same reading announce once, and announcing leaves the
// quota's resource_version alone.
func TestQuotaAlertsAnnounceOnceAcrossWorkers(t *testing.T) {
	t.Parallel()
	const stored = "max_total_bytes"
	a := seedAlertQuota(t, eventtype.QuotaScopeTenant, stored)
	a.set(t, usageColumns[stored], alertCap)
	version := func() (v int64) {
		if err := a.pool.QueryRow(a.ctx, `SELECT resource_version FROM quotas WHERE id = $1`, a.id).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	before := version()
	repo := adapters.NewQuotaAlertRepo(a.pool)
	caps, err := repo.CapsInUse(a.ctx, 80)
	if err != nil || len(caps) != 1 {
		t.Fatalf("caps in use = %+v, %v; want one", caps, err)
	}
	var wins int
	results := make(chan error, 2)
	won := make(chan bool, 2)
	for range 2 {
		go func() {
			ok, err := repo.Announce(a.ctx, caps[0], 100, func(context.Context, pgx.Tx) error { return nil })
			won <- ok
			results <- err
		}()
	}
	for range 2 {
		if <-won {
			wins++
		}
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if wins != 1 {
		t.Errorf("%d workers announced, want 1", wins)
	}
	if after := version(); after != before {
		t.Errorf("resource_version moved from %d to %d", before, after)
	}
}

// A trashed tenant is not told until it is restored; a purged one leaves no
// row, and neither does a deleted bucket.
func TestQuotaAlertsOfATenantOrBucketThatIsGone(t *testing.T) {
	t.Parallel()
	const stored = "max_total_bytes"
	a := seedAlertQuota(t, eventtype.QuotaScopeTenant, stored)
	mustExec(t, a.ctx, a.pool, `UPDATE tenants SET deleted_at = now() WHERE id = $1`, a.f.tenantID)
	a.at(t, stored, 100)
	mustExec(t, a.ctx, a.pool, `UPDATE tenants SET deleted_at = NULL WHERE id = $1`, a.f.tenantID)
	a.at(t, stored, 100, 100)
	mustExec(t, a.ctx, a.pool, `DELETE FROM collections WHERE tenant_id = $1`, a.f.tenantID)
	mustExec(t, a.ctx, a.pool, `DELETE FROM buckets WHERE owner_tenant_id = $1`, a.f.tenantID)
	mustExec(t, a.ctx, a.pool, `DELETE FROM tenants WHERE id = $1`, a.f.tenantID)
	if n := a.alerts(t); n != 0 {
		t.Errorf("%d alert rows after the tenant is gone, want none", n)
	}

	b := seedAlertQuota(t, eventtype.QuotaScopeBucket, stored)
	b.at(t, stored, 100, 100)
	mustExec(t, b.ctx, b.pool, `DELETE FROM collections WHERE tenant_id = $1`, b.f.tenantID)
	mustExec(t, b.ctx, b.pool, `DELETE FROM buckets WHERE name = $1`, b.f.bucket)
	b.tick(t)
	if n := b.alerts(t); n != 0 {
		t.Errorf("%d alert rows after the bucket is gone, want none", n)
	}
}

func (a *alertFixture) alerts(t *testing.T) int {
	t.Helper()
	var n int
	if err := a.pool.QueryRow(a.ctx, `SELECT count(*) FROM quota_alerts`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A subscription for critical quota events receives the cap being reached
// and not the warning before it.
func TestQuotaAlertsReachASeverityFilter(t *testing.T) {
	t.Parallel()
	const stored = "max_total_bytes"
	a := seedAlertQuota(t, eventtype.QuotaScopeTenant, stored)
	// The fixture has a subscription of its own, with no filter.
	critical := uuid.New()
	mustExec(t, a.ctx, a.pool, `INSERT INTO event_subscriptions (id, tenant_id, cel_filter, sink_kind, sink_config)
		VALUES ($1, $2, 'kind == "quota" && severity_level >= 50', 'http', '{"url":"https://example.com/hook"}')`,
		critical, a.f.tenantID)
	runner := &worker.OutboxRunner{Pool: a.pool, Dispatcher: &worker.Dispatcher{}, BatchSize: 100}
	for _, step := range []struct{ percent, deliveries int }{{80, 0}, {100, 1}} {
		a.at(t, stored, step.percent, step.percent)
		if _, err := runner.FanOut(a.ctx); err != nil {
			t.Fatalf("fan out: %v", err)
		}
		var n int
		if err := a.pool.QueryRow(a.ctx, `SELECT count(*) FROM event_deliveries WHERE subscription_id = $1`, critical).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != step.deliveries {
			t.Errorf("%d deliveries after %d%%, want %d", n, step.percent, step.deliveries)
		}
	}
}
