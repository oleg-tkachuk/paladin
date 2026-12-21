-- +goose NO TRANSACTION
-- +goose Up

-- The cascade from a discarded version to its session (158) looks sessions
-- up by version. CONCURRENTLY, and on its own, per CONVENTIONS.md.
CREATE INDEX CONCURRENTLY IF NOT EXISTS multipart_uploads_version_idx
    ON multipart_uploads (version_id) WHERE version_id IS NOT NULL;

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS multipart_uploads_version_idx;
