-- +goose NO TRANSACTION
-- +goose Up

-- The reconciler's scan of PENDING versions whose upload URL has expired
-- (ADR-0054), as objects_presign_expiry_idx serves the objects' own.
-- CONCURRENTLY, and on its own, per CONVENTIONS.md.
CREATE INDEX CONCURRENTLY IF NOT EXISTS object_versions_pending_expiry_idx
    ON object_versions (presign_expires_at) WHERE state = 'PENDING';

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS object_versions_pending_expiry_idx;
