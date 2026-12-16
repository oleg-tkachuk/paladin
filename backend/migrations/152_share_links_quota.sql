-- +goose Up

-- A tenant's own ceiling on its live share links (ADR-0053). NULL: the
-- process-wide limits.share.max_active. Bucket quotas have no such cap: a
-- share link belongs to a tenant, not to a bucket.
ALTER TABLE quotas ADD COLUMN max_share_links_active bigint
    CONSTRAINT quotas_max_share_links_active_nonneg CHECK (max_share_links_active >= 0);

-- +goose Down
ALTER TABLE quotas DROP COLUMN IF EXISTS max_share_links_active;
