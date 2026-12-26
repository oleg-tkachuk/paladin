package worker

import (
	"context"
	"fmt"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"github.com/oleg-tkachuk/paladin/backend/internal/eventtype"
	"github.com/oleg-tkachuk/paladin/backend/internal/metrics"
)

// quotaAlertRearmPoints is how far usage must fall below an announced
// threshold before reaching it again is news. Without it a tenant hovering at
// a threshold would be told on every wobble.
const quotaAlertRearmPoints = 5

// quotaCapReached is the threshold that means the cap itself.
const quotaCapReached = 100

// QuotaCapUsage is one cap of one quota: how full it is, and what was last
// announced about it.
type QuotaCapUsage struct {
	QuotaID uuid.UUID
	// TenantID is whom to tell: the quota's tenant, or the bucket's owner.
	TenantID uuid.UUID
	// BackendID and BucketName are empty for a tenant's quota.
	BackendID  string
	BucketName string
	// Cap is the cap's name, as SetQuota's update_mask spells it.
	Cap         string
	Limit, Used int64
	// PercentFloor and PercentCeil are Used in percent of Limit, rounded
	// each way, so a threshold is neither reached nor left early.
	PercentFloor, PercentCeil int
	// Day is the UTC day a per-day cap's usage belongs to; nil for the
	// other caps.
	Day *time.Time
	// Announced is the last threshold announced, 0 for none. A per-day cap's
	// is today's.
	Announced int
}

// QuotaAlertStore is the slice of the quota tables this worker needs.
type QuotaAlertStore interface {
	// CapsInUse returns the caps at lowest percent or above, and those with
	// an announced threshold whatever their usage. Trashed tenants' are left
	// out: their events would wait for a restore and arrive stale.
	CapsInUse(ctx context.Context, lowest int) ([]QuotaCapUsage, error)
	// Announce stores threshold as announced for u and runs record on the
	// same transaction. It answers false, and does not run record, when that
	// threshold or a higher one is stored already.
	Announce(ctx context.Context, u QuotaCapUsage, threshold int, record func(context.Context, pgx.Tx) error) (bool, error)
	// Lower replaces u's announced threshold with one below it, or with none
	// for 0.
	Lower(ctx context.Context, u QuotaCapUsage, threshold int) error
	// Prune forgets the caps that are no longer set, returning how many.
	Prune(ctx context.Context) (int64, error)
}

// QuotaAlerter emits paladin.quota.threshold_reached when usage reaches a
// configured percent of a cap (specs/007-quota-threshold-events).
//
// It reads the quota rows on a ticker rather than sitting on the upload path:
// uploads completed by a storage event are not charged there, a cap can be
// lowered with no upload at all, and the charge's own errors are ignored, so
// an event written beside it could be lost.
//
// Disabled when Interval <= 0.
type QuotaAlerter struct {
	Store    QuotaAlertStore
	Events   EventProducer
	Interval time.Duration
	// Thresholds are whole percents, ascending.
	Thresholds []int
	Logger     *zap.Logger
}

func (a *QuotaAlerter) Run(ctx context.Context) error {
	return RunTicker(ctx, "quota_alerts", a.Interval, a.Tick)
}

// Tick checks every quota once. A cap that fails is logged and left for the
// next tick; the others are still checked.
func (a *QuotaAlerter) Tick(ctx context.Context) error {
	if len(a.Thresholds) == 0 {
		return nil
	}
	var tickErr error
	if n, err := a.Store.Prune(ctx); err != nil {
		a.log().Warn("failed to forget the alerts of caps no longer set", zap.Error(err))
		keepFirst(&tickErr, err)
	} else if n > 0 {
		a.log().Debug("forgot the alerts of caps no longer set", zap.Int64("rows", n))
	}
	caps, err := a.Store.CapsInUse(ctx, a.Thresholds[0])
	if err != nil {
		a.log().Warn("failed to read quota usage", zap.Error(err))
		keepFirst(&tickErr, err)
		return tickErr
	}
	for _, u := range caps {
		if err := a.check(ctx, u); err != nil {
			a.log().Warn("failed to check a quota cap",
				zap.String("quota_id", u.QuotaID.String()), zap.String("cap", u.Cap), zap.Error(err))
			keepFirst(&tickErr, err)
		}
	}
	return tickErr
}

// check announces the highest threshold u has reached if it is above the last
// one announced, and lowers the record once usage has fallen clear of it.
func (a *QuotaAlerter) check(ctx context.Context, u QuotaCapUsage) error {
	reached := a.reached(u.PercentFloor)
	switch {
	case reached > u.Announced:
		return a.announce(ctx, u, reached)
	case reached < u.Announced && u.PercentCeil <= u.Announced-quotaAlertRearmPoints:
		return a.Store.Lower(ctx, u, reached)
	}
	return nil
}

// reached is the highest threshold at or below percent, 0 for none.
func (a *QuotaAlerter) reached(percent int) int {
	highest := 0
	for _, t := range a.Thresholds {
		if t <= percent {
			highest = t
		}
	}
	return highest
}

func (a *QuotaAlerter) announce(ctx context.Context, u QuotaCapUsage, threshold int) error {
	evt := quotaThresholdEvent(u, threshold, time.Now().UTC())
	announced, err := a.Store.Announce(ctx, u, threshold, func(ctx context.Context, tx pgx.Tx) error {
		return a.Events.RecordTx(ctx, tx, evt.TenantID, evt)
	})
	if err != nil || !announced {
		return err
	}
	metrics.RecordQuotaThresholdReached(ctx, quotaScope(u), u.Cap, threshold)
	a.log().Info("quota threshold reached",
		zap.String("quota_id", u.QuotaID.String()), zap.String("tenant_id", evt.TenantID),
		zap.String("cap", u.Cap), zap.Int("threshold_percent", threshold),
		zap.Int64("used", u.Used), zap.Int64("limit", u.Limit))
	return nil
}

func quotaScope(u QuotaCapUsage) string {
	if u.BucketName != "" {
		return eventtype.QuotaScopeBucket
	}
	return eventtype.QuotaScopeTenant
}

// quotaThresholdEvent is the event for u reaching threshold. It names no
// actor: usage got there, not a caller.
func quotaThresholdEvent(u QuotaCapUsage, threshold int, at time.Time) Event {
	tenant := u.TenantID.String()
	severity := eventtype.SeverityWarning
	if threshold >= quotaCapReached {
		severity = eventtype.SeverityCritical
	}
	payload := map[string]any{
		eventtype.PayloadTenantID:         tenant,
		eventtype.PayloadQuotaScope:       quotaScope(u),
		eventtype.PayloadCap:              u.Cap,
		eventtype.PayloadThresholdPercent: threshold,
		eventtype.PayloadUsed:             u.Used,
		eventtype.PayloadLimit:            u.Limit,
		eventtype.PayloadSeverity:         severity,
	}
	resource := fmt.Sprintf(eventtype.TenantQuotaResource, tenant)
	if u.BucketName != "" {
		payload[eventtype.PayloadBackendID] = u.BackendID
		payload[eventtype.PayloadBucketName] = u.BucketName
		resource = fmt.Sprintf(eventtype.BucketQuotaResource, tenant, u.BackendID, u.BucketName)
	}
	if u.Day != nil {
		payload[eventtype.PayloadDay] = u.Day.Format(time.DateOnly)
	}
	return Event{
		Type:         eventtype.QuotaThresholdReached,
		At:           at,
		TenantID:     tenant,
		ResourceName: resource,
		Payload:      payload,
	}
}

func (a *QuotaAlerter) log() *zap.Logger {
	if a.Logger == nil {
		return zap.NewNop()
	}
	return a.Logger
}
