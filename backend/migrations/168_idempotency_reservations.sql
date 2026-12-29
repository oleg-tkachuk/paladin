-- +goose Up

-- An Idempotency-Key whose first call is still running. A response is
-- memoised only once its handler returns, so two calls with one key that
-- overlapped both ran. The row is taken before the handler and removed with
-- the response's insert, or when the handler fails.
--
-- A table of its own because idempotency_keys is partitioned on expires_at:
-- every unique constraint there includes it, so none can hold one row per
-- key.
CREATE TABLE idempotency_reservations (
    tenant_id  uuid        NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    method     text        NOT NULL,
    principal  text        NOT NULL,
    key        text        NOT NULL,
    -- The call that holds it: only that call may release it.
    holder     uuid        NOT NULL,
    -- When another call may take it over, for a replica that died holding it.
    expires_at timestamptz NOT NULL,
    PRIMARY KEY (tenant_id, method, principal, key)
);
CREATE INDEX idx_idempotency_reservations_expiry ON idempotency_reservations (expires_at);

ALTER TABLE idempotency_reservations ENABLE ROW LEVEL SECURITY;
ALTER TABLE idempotency_reservations FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON idempotency_reservations FOR ALL
    USING (tenant_id = paladin_session_tenant_id()
           OR paladin_session_cross_tenant())
    WITH CHECK (tenant_id = paladin_session_tenant_id());

-- Who the memoised response was given to. A replay runs no handler and so no
-- authorization, and the key alone let anyone in the tenant who knew it read
-- another caller's response. NULL is a row from before this column: it
-- matches no caller and lives out its TTL (24h).
ALTER TABLE idempotency_keys ADD COLUMN principal text;

-- +goose Down
ALTER TABLE idempotency_keys DROP COLUMN principal;
DROP TABLE idempotency_reservations;
