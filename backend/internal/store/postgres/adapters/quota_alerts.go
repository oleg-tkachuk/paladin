package adapters

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/oleg-tkachuk/paladin/backend/internal/worker"
)

// QuotaAlertRepo reads how full each quota cap is and keeps the threshold last
// announced for it, in `quota_alerts`.
//
// Pool contract, as QuotaReconcileRepo's: a BYPASSRLS pool. On the RLS-scoped
// runtime pool with no tenant these statements match no rows, and nobody
// would ever be told.
type QuotaAlertRepo struct {
	pool *pgxpool.Pool
}

func NewQuotaAlertRepo(pool *pgxpool.Pool) *QuotaAlertRepo {
	return &QuotaAlertRepo{pool: pool}
}

var _ worker.QuotaAlertStore = (*QuotaAlertRepo)(nil)

// quotaCapsSQL is every cap that is set, of both quota tables, one row each.
//
// A cap of 0 is left out: it forbids uploads by intent, and usage has no
// percent of it. A per-day counter last reset before today holds an earlier
// day's usage until the reconciler rolls it or the day's first upload does
// (IncrementQuotaUsage), so it reads as 0.
const quotaCapsSQL = `
quota_rows AS (
    SELECT q.id, q.tenant_id, ''::text AS backend_name, ''::text AS bucket_name,
           q.max_total_bytes, q.max_object_count, q.max_bytes_per_day, q.max_objects_per_day,
           q.usage_total_bytes, q.usage_object_count, q.usage_bytes_today, q.usage_objects_today,
           q.last_reset_at
      FROM quotas q
    UNION ALL
    SELECT q.id, b.owner_tenant_id, sb.name, b.name,
           q.max_total_bytes, q.max_object_count, q.max_bytes_per_day, q.max_objects_per_day,
           q.usage_total_bytes, q.usage_object_count, q.usage_bytes_today, q.usage_objects_today,
           q.last_reset_at
      FROM bucket_quotas q
      JOIN buckets b           ON b.id = q.bucket_id
      JOIN storage_backends sb ON sb.id = b.backend_id
),
today AS (
    SELECT date_trunc('day', now(), 'UTC') AS starts,
           (now() AT TIME ZONE 'UTC')::date AS day
),
caps AS (
    SELECT r.id AS quota_id, r.tenant_id, r.backend_name, r.bucket_name, c.cap, c.max, c.day,
           CASE WHEN c.day IS NULL OR r.last_reset_at >= today.starts THEN c.used ELSE 0 END AS used
      FROM quota_rows r
     CROSS JOIN today
     CROSS JOIN LATERAL (VALUES
           ('max_total_bytes',     r.max_total_bytes,     r.usage_total_bytes,   NULL::date),
           ('max_object_count',    r.max_object_count,    r.usage_object_count,  NULL::date),
           ('max_bytes_per_day',   r.max_bytes_per_day,   r.usage_bytes_today,   today.day),
           ('max_objects_per_day', r.max_objects_per_day, r.usage_objects_today, today.day)
         ) AS c(cap, max, used, day)
     WHERE c.max > 0
)`

// maxReportedPercent bounds the percent read back, so usage far past a small
// cap still fits an int.
const maxReportedPercent = 1000

// An alert of another day says nothing about today's usage, so it reads as
// none. numeric, since usage * 100 can overflow a bigint.
const capsInUseSQL = `
WITH ` + quotaCapsSQL + `,
measured AS (
    SELECT caps.*, caps.used::numeric * 100 / caps.max AS percent,
           a.quota_id IS NOT NULL AS has_alert,
           CASE WHEN a.day IS NOT DISTINCT FROM caps.day THEN a.threshold_percent END AS announced
      FROM caps
      JOIN tenants t ON t.id = caps.tenant_id AND t.deleted_at IS NULL
      LEFT JOIN quota_alerts a ON a.quota_id = caps.quota_id AND a.cap = caps.cap
)
SELECT quota_id, tenant_id, backend_name, bucket_name, cap, max, used, day,
       LEAST(floor(percent), $2)::int, LEAST(ceil(percent), $2)::int,
       COALESCE(announced, 0)::int
  FROM measured
 WHERE percent >= $1 OR has_alert
 ORDER BY quota_id, cap`

// CapsInUse implements worker.QuotaAlertStore.
func (r *QuotaAlertRepo) CapsInUse(ctx context.Context, lowest int) ([]worker.QuotaCapUsage, error) {
	rows, err := r.pool.Query(ctx, capsInUseSQL, lowest, maxReportedPercent)
	if err != nil {
		return nil, fmt.Errorf("read quota caps in use: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (worker.QuotaCapUsage, error) {
		var u worker.QuotaCapUsage
		var quota, tenant pgtype.UUID
		var day pgtype.Date
		if err := row.Scan(&quota, &tenant, &u.BackendID, &u.BucketName, &u.Cap, &u.Limit, &u.Used, &day,
			&u.PercentFloor, &u.PercentCeil, &u.Announced); err != nil {
			return u, err
		}
		u.QuotaID, u.TenantID = uuidFrom(quota), uuidFrom(tenant)
		if day.Valid {
			u.Day = &day.Time
		}
		return u, nil
	})
	if err != nil {
		return nil, fmt.Errorf("read quota caps in use: %w", err)
	}
	return out, nil
}

// The WHERE is what makes an announcement happen once: a second worker on the
// same reading finds the threshold stored and updates nothing. NULL days, of
// the caps that are not per day, compare as neither older nor newer.
const announceQuotaAlertSQL = `
INSERT INTO quota_alerts (quota_id, cap, tenant_id, threshold_percent, day)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (quota_id, cap) DO UPDATE SET
    tenant_id         = EXCLUDED.tenant_id,
    threshold_percent = EXCLUDED.threshold_percent,
    day               = EXCLUDED.day,
    announced_at      = now()
WHERE quota_alerts.day < EXCLUDED.day
   OR (quota_alerts.day IS NOT DISTINCT FROM EXCLUDED.day
       AND quota_alerts.threshold_percent < EXCLUDED.threshold_percent)`

// Announce implements worker.QuotaAlertStore.
func (r *QuotaAlertRepo) Announce(ctx context.Context, u worker.QuotaCapUsage, threshold int, record func(context.Context, pgx.Tx) error) (bool, error) {
	announced := false
	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, announceQuotaAlertSQL,
			pgUUID(u.QuotaID), u.Cap, pgUUID(u.TenantID), threshold, alertDay(u.Day))
		if err != nil {
			return fmt.Errorf("store quota alert: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return nil
		}
		announced = true
		return record(ctx, tx)
	})
	if err != nil {
		return false, err
	}
	return announced, nil
}

// Both match the threshold that was read, so a higher one another worker has
// announced since is kept.
const (
	forgetQuotaAlertSQL = `
DELETE FROM quota_alerts
 WHERE quota_id = $1 AND cap = $2 AND threshold_percent = $3 AND day IS NOT DISTINCT FROM $4`
	lowerQuotaAlertSQL = `
UPDATE quota_alerts SET threshold_percent = $5
 WHERE quota_id = $1 AND cap = $2 AND threshold_percent = $3 AND day IS NOT DISTINCT FROM $4`
)

// Lower implements worker.QuotaAlertStore.
func (r *QuotaAlertRepo) Lower(ctx context.Context, u worker.QuotaCapUsage, threshold int) error {
	args := []any{pgUUID(u.QuotaID), u.Cap, u.Announced, alertDay(u.Day)}
	sql := forgetQuotaAlertSQL
	if threshold > 0 {
		sql, args = lowerQuotaAlertSQL, append(args, threshold)
	}
	if _, err := r.pool.Exec(ctx, sql, args...); err != nil {
		return fmt.Errorf("lower quota alert: %w", err)
	}
	return nil
}

const pruneQuotaAlertsSQL = `
WITH ` + quotaCapsSQL + `
DELETE FROM quota_alerts a
 WHERE NOT EXISTS (SELECT 1 FROM caps WHERE caps.quota_id = a.quota_id AND caps.cap = a.cap)`

// Prune implements worker.QuotaAlertStore.
func (r *QuotaAlertRepo) Prune(ctx context.Context) (int64, error) {
	tag, err := r.pool.Exec(ctx, pruneQuotaAlertsSQL)
	if err != nil {
		return 0, fmt.Errorf("prune quota alerts: %w", err)
	}
	return tag.RowsAffected(), nil
}

func alertDay(day *time.Time) pgtype.Date {
	if day == nil {
		return pgtype.Date{}
	}
	return pgtype.Date{Time: *day, Valid: true}
}
