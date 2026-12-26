package worker

import (
	"context"
	"errors"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/oleg-tkachuk/paladin/backend/internal/eventtype"
)

// fakeQuotaAlertStore answers with caps and records what the alerter does.
type fakeQuotaAlertStore struct {
	caps      []QuotaCapUsage
	failFor   uuid.UUID
	announced []int
	lowered   []int
	lowest    int
}

func (f *fakeQuotaAlertStore) CapsInUse(_ context.Context, lowest int) ([]QuotaCapUsage, error) {
	f.lowest = lowest
	return f.caps, nil
}

func (f *fakeQuotaAlertStore) Announce(ctx context.Context, u QuotaCapUsage, threshold int, record func(context.Context, pgx.Tx) error) (bool, error) {
	if u.QuotaID == f.failFor {
		return false, errors.New("no connection")
	}
	f.announced = append(f.announced, threshold)
	return true, record(ctx, nil)
}

func (f *fakeQuotaAlertStore) Lower(_ context.Context, _ QuotaCapUsage, threshold int) error {
	f.lowered = append(f.lowered, threshold)
	return nil
}

func (f *fakeQuotaAlertStore) Prune(context.Context) (int64, error) { return 0, nil }

type recordedEvents struct{ events []Event }

func (r *recordedEvents) RecordTx(_ context.Context, _ pgx.Tx, _ string, evt Event) error {
	r.events = append(r.events, evt)
	return nil
}

func TestQuotaAlerterDecides(t *testing.T) {
	t.Parallel()
	const none = -1
	for name, tc := range map[string]struct {
		floor, ceil, last int
		announce, lower   int
	}{
		"below every threshold":             {79, 80, 0, none, none},
		"reaches the first":                 {80, 80, 0, 80, none},
		"already announced":                 {85, 86, 80, none, none},
		"reaches the next":                  {90, 90, 80, 90, none},
		"jumps over two":                    {120, 120, 0, 100, none},
		"dips under, not clear of it":       {75, 76, 80, none, none},
		"falls clear of the first":          {75, 75, 80, none, 0},
		"falls clear of the cap to another": {94, 95, 100, none, 90},
		"falls under a removed threshold":   {85, 85, 95, none, 80},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			store := &fakeQuotaAlertStore{caps: []QuotaCapUsage{{
				QuotaID: uuid.New(), TenantID: uuid.New(), PercentFloor: tc.floor, PercentCeil: tc.ceil, Announced: tc.last,
			}}}
			a := &QuotaAlerter{Store: store, Events: &recordedEvents{}, Thresholds: []int{80, 90, 100}}
			require.NoError(t, a.Tick(t.Context()))
			assert.Equal(t, 80, store.lowest)
			assert.Equal(t, expected(tc.announce), store.announced, "announced")
			assert.Equal(t, expected(tc.lower), store.lowered, "lowered")
		})
	}
}

// expected is the one threshold a case wants, or nothing for a negative one.
func expected(threshold int) []int {
	if threshold < 0 {
		return nil
	}
	return []int{threshold}
}

// One cap that cannot be written does not keep the others from being told,
// and the tick reports it.
func TestQuotaAlerterCarriesOnPastAFailure(t *testing.T) {
	t.Parallel()
	bad, good := uuid.New(), uuid.New()
	store := &fakeQuotaAlertStore{failFor: bad, caps: []QuotaCapUsage{
		{QuotaID: bad, PercentFloor: 80, PercentCeil: 80}, {QuotaID: good, PercentFloor: 90, PercentCeil: 90},
	}}
	events := &recordedEvents{}
	a := &QuotaAlerter{Store: store, Events: events, Thresholds: []int{80, 90}}
	require.Error(t, a.Tick(t.Context()))
	assert.Equal(t, []int{90}, store.announced)
	assert.Len(t, events.events, 1)
}

func TestQuotaThresholdEvent(t *testing.T) {
	t.Parallel()
	tenant := uuid.New()
	day := time.Date(2026, time.December, 26, 0, 0, 0, 0, time.UTC)

	evt := quotaThresholdEvent(QuotaCapUsage{TenantID: tenant, Cap: "max_bytes_per_day", Limit: 1000, Used: 900, Day: &day}, 90, day)
	assert.Equal(t, eventtype.QuotaThresholdReached, evt.Type)
	assert.Equal(t, "tenants/"+tenant.String()+"/quota", evt.ResourceName)
	assert.Empty(t, evt.ActorSubject)
	assert.Equal(t, map[string]any{
		"tenant_id": tenant.String(), "scope": "tenant", "cap": "max_bytes_per_day", "threshold_percent": 90,
		"used": int64(900), "limit": int64(1000), "day": "2026-12-26", "severity": "warning",
	}, evt.Payload)
	assert.Equal(t, sevWarning, classifyEvent(evt))
	assert.Equal(t, "quota", kindFromType(evt.Type))
	assert.False(t, eventtype.OptIn(evt.Type), "an empty filter receives it")

	evt = quotaThresholdEvent(QuotaCapUsage{TenantID: tenant, BackendID: "be", BucketName: "bkt", Cap: "max_total_bytes", Limit: 10, Used: 10}, 100, day)
	assert.Equal(t, "tenants/"+tenant.String()+"/buckets/be/bkt/quota", evt.ResourceName)
	assert.Equal(t, map[string]any{
		"tenant_id": tenant.String(), "scope": "bucket", "backend_id": "be", "bucket_name": "bkt", "cap": "max_total_bytes",
		"threshold_percent": 100, "used": int64(10), "limit": int64(10), "severity": "critical",
	}, evt.Payload)
	assert.Equal(t, sevCritical, classifyEvent(evt))
}
