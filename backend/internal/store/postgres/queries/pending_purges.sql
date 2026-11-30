-- Purge debt: the retry handle for bytes whose DB row is already gone.
-- See ADR-0017 and migrations/001_initial_schema.sql: storage_path is
-- denormalised here because the object row is gone before the purge runs.

-- name: InsertPendingPurge :exec
-- storage_key is the deleted row's: the path its bytes are at (ADR-0052).
INSERT INTO pending_purges (
    id, tenant_id, object_id, bucket_id, collection_name, path, storage_key
) VALUES ($1, $2, $3,
          (SELECT b.id FROM buckets b
             JOIN storage_backends sb ON sb.id = b.backend_id
            WHERE sb.name = $4 AND b.name = $5),
          $6, $7, sqlc.arg('storage_key'));

-- name: InsertMigrationPurgeDebts :execrows
-- The purge of an object while its tenant migrates (ADR-0051): one debt for
-- each bucket of the migration other than the one the object is placed in,
-- which InsertPendingPurge recorded. Run on the transaction that deletes the
-- row, after the delete, so the debts exist exactly when the row is gone.
--
-- In the owing states (migstate.Owing) the object may have a copy in either
-- bucket: a move leaves the source's copy until cleanup, a rollback's move
-- leaves the target's, and a failed attempt leaves its copies in the target —
-- through the retry's 'provisioning' too, until its moves overwrite them.
-- 'cleaned' has removed the source copies. Only a ready
-- bucket: a first attempt's target is still being provisioned and holds
-- nothing, nor does one whose provisioning failed, and a debt there would
-- stay pinned behind the bucket gate. Only while the bound bucket is one of
-- the two: a public collection never moves, and its bucket is neither.
-- migration_copy marks the debts as the migration's: they announce nothing.
INSERT INTO pending_purges (tenant_id, object_id, bucket_id, collection_name, path, storage_key, migration_copy)
SELECT m.tenant_id, sqlc.arg('object_id'), x.bucket_id,
       sqlc.arg('collection_name'), sqlc.arg('path'), sqlc.arg('storage_key'), true
  FROM tenant_storage_migrations m
 CROSS JOIN LATERAL (VALUES (m.source_bucket_id), (m.target_bucket_id)) AS x (bucket_id)
  JOIN buckets b ON b.id = x.bucket_id
  JOIN (SELECT bb.id FROM buckets bb
          JOIN storage_backends sb ON sb.id = bb.backend_id
         WHERE sb.name = sqlc.arg('bound_backend_name') AND bb.name = sqlc.arg('bound_bucket_name')) bound
    ON bound.id IN (m.source_bucket_id, m.target_bucket_id)
 WHERE m.tenant_id = sqlc.arg('tenant_id')
   AND m.state = ANY(sqlc.arg('owing_states')::text[])
   AND b.provision_state = 'ready'
   AND x.bucket_id <> bound.id;

-- name: DeletePendingPurge :execrows
DELETE FROM pending_purges WHERE id = $1;

-- ListDuePurges claims work for one drainer tick. FOR UPDATE SKIP LOCKED so
-- concurrent worker replicas divide the backlog instead of colliding on it —
-- the same claim discipline the event-delivery outbox uses.
-- name: ListDuePurges :many
-- Backend and bucket come back by NAME: the storage adapter addresses S3 by
-- name, and the bucket still exists even though the object row does not.
-- Each row carries its bucket's id and the state the bucket gate decides on
-- (bucketgate.State): the drainer asks the gate in Go and claims again without
-- the buckets it refused, whose debt stays due, untouched, for a tick whose
-- gate admits it.
--
-- A debt for the key a deleted row's upload URL could write (writable_until,
-- migration 139) is due only once that URL is past its expiry by the
-- write-settle grace: a PUT the store accepted before the expiry may still be
-- landing until then, and the key is deleted after it.
SELECT p.id, p.tenant_id, p.object_id, p.collection_name, p.path, p.storage_key, p.attempts,
       p.migration_copy, p.writable_until,
       sb.name AS backend_name,
       b.name  AS bucket_name,
       b.id    AS bucket_id,
       sb.enabled, sb.read_only, b.provision_state
  FROM pending_purges p
  JOIN buckets b           ON b.id = p.bucket_id
  JOIN storage_backends sb ON sb.id = b.backend_id
 WHERE p.next_attempt_at <= now()
   AND (p.writable_until IS NULL
        OR p.writable_until < now() - sqlc.arg('write_settle_grace')::interval)
   AND NOT (p.bucket_id = ANY(coalesce(sqlc.arg('deferred_bucket_ids')::uuid[], '{}')))
 ORDER BY p.next_attempt_at
 LIMIT $1
 FOR UPDATE OF p SKIP LOCKED;

-- ReschedulePendingPurge records a failed attempt and pushes the row out by
-- the caller-computed backoff. Attempts is bumped here rather than in the
-- worker so a crash between the storage call and this update cannot lose the
-- count.
-- name: ReschedulePendingPurge :exec
UPDATE pending_purges
   SET attempts        = attempts + 1,
       last_error      = $2,
       next_attempt_at = now() + $3::interval
 WHERE id = $1;
