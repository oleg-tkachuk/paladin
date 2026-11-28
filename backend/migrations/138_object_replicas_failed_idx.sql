-- +goose NO TRANSACTION
-- +goose Up

-- A bucket's failed replicas, in the order the admin API lists them
-- (ListFailedReplicas, ADR-0050): a row whose last attempt failed and that is
-- still due. Partial, so a bucket whose replicas are current costs nothing,
-- and a listing reads only its failures however many objects it replicates.
-- Concurrently, in a file of its own (CONVENTIONS.md).
CREATE INDEX CONCURRENTLY IF NOT EXISTS object_replicas_failed_idx
    ON object_replicas (source_bucket_id, tenant_id, collection_name, path)
    WHERE attempts > 0 AND next_attempt_at IS NOT NULL;

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS object_replicas_failed_idx;
