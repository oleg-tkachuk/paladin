-- +goose Up

-- The authorization decision log (ADR-0055, specs/006-policy-replay): what
-- the Cedar engine was asked and what it answered, for replaying a candidate
-- policy over. Written in the background by the planes while
-- features.authz_decision_log is on. It is not an access log: calls are
-- counted in full, their inputs only sampled, and rows are kept for
-- authz_decision_log.retention.
--
-- Three tables, partitioned by day; PartitionMaintainer creates and drops
-- the partitions. A tenant's rows go with it when it is purged.

-- How many decisions each group had in an hour. Replicas add to one row.
CREATE TABLE authz_decision_groups (
    tenant_id  uuid        NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    hour       timestamptz NOT NULL,
    -- '' for a decision on the tenant itself.
    collection text        NOT NULL,
    principal  text        NOT NULL,
    action     text        NOT NULL,
    allowed    boolean     NOT NULL,
    calls      bigint      NOT NULL CHECK (calls > 0),
    PRIMARY KEY (tenant_id, hour, collection, principal, action, allowed)
) PARTITION BY RANGE (hour);
CREATE TABLE authz_decision_groups_default PARTITION OF authz_decision_groups DEFAULT;

-- A sample of a group's distinct inputs, each complete enough to evaluate
-- again.
CREATE TABLE authz_decision_inputs (
    id            uuid        NOT NULL,
    tenant_id     uuid        NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    collection    text        NOT NULL,
    principal     text        NOT NULL,
    action        text        NOT NULL,
    allowed       boolean     NOT NULL,
    -- A policy failed to evaluate, which the engine answers with a deny.
    errored       boolean     NOT NULL,
    first_at      timestamptz NOT NULL,
    last_at       timestamptz NOT NULL,
    calls         bigint      NOT NULL CHECK (calls > 0),
    -- SHA-256 over every policy layer that decided, the built-in one included.
    policy_hash   bytea       NOT NULL CHECK (octet_length(policy_hash) = 32),
    -- The shape of input (decisionlog.InputVersion).
    input_version smallint    NOT NULL,
    input         jsonb       NOT NULL,
    PRIMARY KEY (id, first_at)
) PARTITION BY RANGE (first_at);
CREATE TABLE authz_decision_inputs_default PARTITION OF authz_decision_inputs DEFAULT;
CREATE INDEX idx_authz_decision_inputs_group
    ON authz_decision_inputs (tenant_id, collection, principal, action, allowed, first_at DESC);

-- What was recorded when, and how many decisions were not. A row with no
-- tenant is a role's own: that it was recording in the hour at all, which
-- tells an hour without recording from a quiet one, and the decisions it lost
-- without knowing whose they were.
CREATE TABLE authz_recorder_coverage (
    hour         timestamptz NOT NULL,
    role         text        NOT NULL,
    tenant_id    uuid        REFERENCES tenants(id) ON DELETE CASCADE,
    first_at     timestamptz NOT NULL,
    last_at      timestamptz NOT NULL,
    not_recorded bigint      NOT NULL CHECK (not_recorded >= 0),
    UNIQUE NULLS NOT DISTINCT (hour, role, tenant_id)
) PARTITION BY RANGE (hour);
CREATE TABLE authz_recorder_coverage_default PARTITION OF authz_recorder_coverage DEFAULT;
CREATE INDEX idx_authz_recorder_coverage_tenant ON authz_recorder_coverage (tenant_id, hour);

ALTER TABLE authz_decision_groups ENABLE ROW LEVEL SECURITY;
ALTER TABLE authz_decision_groups FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON authz_decision_groups FOR ALL
    USING (tenant_id = paladin_session_tenant_id()
           OR paladin_session_cross_tenant())
    WITH CHECK (tenant_id = paladin_session_tenant_id());

ALTER TABLE authz_decision_inputs ENABLE ROW LEVEL SECURITY;
ALTER TABLE authz_decision_inputs FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON authz_decision_inputs FOR ALL
    USING (tenant_id = paladin_session_tenant_id()
           OR paladin_session_cross_tenant())
    WITH CHECK (tenant_id = paladin_session_tenant_id());

-- A role's own rows name no tenant and tell nothing about one.
ALTER TABLE authz_recorder_coverage ENABLE ROW LEVEL SECURITY;
ALTER TABLE authz_recorder_coverage FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON authz_recorder_coverage FOR ALL
    USING (tenant_id IS NULL
           OR tenant_id = paladin_session_tenant_id()
           OR paladin_session_cross_tenant())
    WITH CHECK (tenant_id IS NULL
                OR tenant_id = paladin_session_tenant_id());

-- +goose Down
DROP TABLE authz_recorder_coverage;
DROP TABLE authz_decision_inputs;
DROP TABLE authz_decision_groups;
