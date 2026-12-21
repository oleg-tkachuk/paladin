-- +goose NO TRANSACTION
-- +goose Up

-- A key belongs to one version at most (ADR-0054), as it belongs to one
-- object row (ADR-0052). NULLs, a marker's and a released key's, do not
-- collide. CONCURRENTLY, and on its own, per CONVENTIONS.md.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS object_versions_storage_key_key
    ON object_versions (storage_key);

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS object_versions_storage_key_key;
