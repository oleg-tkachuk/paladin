-- +goose NO TRANSACTION
-- +goose Up

-- The delivery claim takes due rows tenant by tenant, earliest due first
-- within each, so one tenant's backlog does not hold back the rest. The
-- tenant-only index stays: the outbox-depth gauge reads it index-only.
CREATE INDEX CONCURRENTLY IF NOT EXISTS event_deliveries_pending_tenant_due_idx
    ON event_deliveries (tenant_id, next_attempt_at)
    WHERE status = 'pending';

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS event_deliveries_pending_tenant_due_idx;
