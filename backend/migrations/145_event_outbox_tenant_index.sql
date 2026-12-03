-- +goose NO TRANSACTION
-- +goose Up

-- The fan-out takes recorded events tenant by tenant, oldest first within
-- each, so one tenant's burst does not hold back the rest. Tenant-leading so
-- the claim can step from one tenant to the next and read each one's oldest
-- rows from the index. CONCURRENTLY, and on its own, per CONVENTIONS.md.
CREATE INDEX CONCURRENTLY IF NOT EXISTS event_outbox_tenant_created_idx
    ON event_outbox (tenant_id, created_at);

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS event_outbox_tenant_created_idx;
