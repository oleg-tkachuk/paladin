-- +goose Up

-- The highest threshold paladin.quota.threshold_reached has announced for
-- each cap of each quota (specs/007-quota-threshold-events). It is what keeps
-- the worker from announcing one threshold on every tick. Not columns of
-- `quotas`: every update there moves resource_version, which would fail a
-- concurrent SetQuota.
CREATE TABLE quota_alerts (
    -- A row of quotas or of bucket_quotas, which share one id space (ADR-0025),
    -- so no foreign key can name it; the worker removes the rows of a quota
    -- that is gone.
    quota_id          uuid        NOT NULL,
    cap               text        NOT NULL,
    -- Whom it was announced to: the quota's tenant, or the bucket's owner.
    tenant_id         uuid        NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
    threshold_percent smallint    NOT NULL CHECK (threshold_percent BETWEEN 1 AND 100),
    -- The UTC day a per-day cap's usage belongs to; NULL for the other caps.
    day               date,
    announced_at      timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (quota_id, cap)
);
CREATE INDEX idx_quota_alerts_tenant ON quota_alerts (tenant_id);

ALTER TABLE quota_alerts ENABLE ROW LEVEL SECURITY;
ALTER TABLE quota_alerts FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON quota_alerts FOR ALL
    USING (tenant_id = paladin_session_tenant_id()
           OR paladin_session_cross_tenant())
    WITH CHECK (tenant_id = paladin_session_tenant_id());

-- +goose Down
DROP TABLE quota_alerts;
