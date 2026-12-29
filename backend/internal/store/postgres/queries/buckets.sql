-- Bucket queries. A bucket is a physical S3 bucket inside a storage backend.
-- Created lazily via BucketService.CreateBucket; Collection rows FK to the
-- bucket_id foreign key.

-- name: CreateBucket :exec
-- Idempotent: a duplicate (backend_id, name) is a no-op so that the
-- handler can return the existing row instead of erroring. The S3-side
-- CreateBucket is also idempotent (s3adapter swallows BucketAlreadyOwnedByYou),
-- so the API surface stays consistently retry-safe.
INSERT INTO buckets (backend_id, name, display_name, region, labels)
VALUES ((SELECT sb.id FROM storage_backends sb WHERE sb.name = $1),
        $2, $3, $4, $5)
ON CONFLICT (backend_id, name) DO NOTHING;

-- name: GetBucket :one
SELECT sqlc.embed(buckets),
       (SELECT sb.name FROM storage_backends sb WHERE sb.id = buckets.backend_id) AS backend_name
FROM buckets
WHERE id = (SELECT b2.id FROM buckets b2
              JOIN storage_backends sb2 ON sb2.id = b2.backend_id
             WHERE sb2.name = $1 AND b2.name = $2);

-- name: UpdateBucket :execrows
-- expected_version=0 disables the OCC guard (force update).
UPDATE buckets
SET display_name = COALESCE(sqlc.narg('display_name'), display_name),
    labels       = COALESCE(sqlc.narg('labels'),       labels)
WHERE id = (SELECT b2.id FROM buckets b2
              JOIN storage_backends sb2 ON sb2.id = b2.backend_id
             WHERE sb2.name = $1 AND b2.name = $2)
  AND (sqlc.arg('expected_version')::bigint = 0
       OR resource_version = sqlc.arg('expected_version')::bigint);

-- name: DeleteBucket :execrows
DELETE FROM buckets
WHERE id = (SELECT b2.id FROM buckets b2
              JOIN storage_backends sb2 ON sb2.id = b2.backend_id
             WHERE sb2.name = $1 AND b2.name = $2)
  AND (sqlc.arg('expected_version')::bigint = 0
       OR resource_version = sqlc.arg('expected_version')::bigint);

-- name: DropBucketUploadURLDebts :one
-- The delete of a bucket takes the debts for the keys deleted objects' upload
-- URLs could still write in it (migration 139), on the delete's transaction.
-- Paladin owes those keys only while it holds the bucket: once the operator
-- deletes it, its contents are the operator's — removed with it on the
-- backend, or left to them — and a URL signed for it writes outside Paladin.
-- A debt for bytes an object or one of its versions owned is kept, and refuses
-- the delete; a version's (migration 169) only while the bucket is not being
-- deleted already, where the drainer would never pay it. Through
-- drop_bucket_upload_url_debts, which sees every tenant's debts whatever the
-- caller's session (migration 139). No bucket by those names drops none.
SELECT COALESCE(drop_bucket_upload_url_debts(b.id), 0)::bigint AS dropped
  FROM storage_backends sb
  JOIN buckets b ON b.backend_id = sb.id AND b.name = $2
 WHERE sb.name = $1;

-- name: ListBuckets :many
SELECT sqlc.embed(b), sb.name AS backend_name
FROM buckets b
JOIN storage_backends sb ON sb.id = b.backend_id
WHERE (sqlc.narg('backend_id')::text IS NULL OR sb.name = sqlc.narg('backend_id')::text)
  AND (sqlc.narg('after_name')::text IS NULL
       OR (sb.name, b.name) > (sqlc.narg('after_backend_id')::text, sqlc.narg('after_name')::text))
ORDER BY sb.name, b.name
LIMIT sqlc.arg('page_size');

-- name: ListDeletingBucketUploadURLDebts :many
-- The keys a bucket marked for deletion still owes with writable_until set
-- (migrations 139 and 155): what a deleted object's upload URL could write, and
-- the bytes of its older versions. They hold no delete of the bucket, and the
-- purge drainer pays nothing in a bucket being deleted, so the reconciler
-- deletes them before the backend bucket. Paged by id.
SELECT p.id, p.tenant_id, p.storage_key
  FROM pending_purges p
  JOIN buckets b           ON b.id = p.bucket_id
  JOIN storage_backends sb ON sb.id = b.backend_id
 WHERE sb.name = sqlc.arg('backend_name') AND b.name = sqlc.arg('bucket_name')
   AND b.provision_state IN ('deleting', 'deletion_failed')
   AND p.writable_until IS NOT NULL
   AND p.id > sqlc.arg('after_id')::uuid
 ORDER BY p.id
 LIMIT sqlc.arg('limit_count')::int;

-- name: CountBucketReferences :many
--
-- Every relation that holds a bucket under ON DELETE RESTRICT, counted in one
-- round trip. The list is not a guess: it is the RESTRICT set as the schema
-- declares it, and TestBucketReferenceListMatchesSchema (integration) reads
-- pg_constraint and fails if the two ever diverge. CASCADE dependents
-- (replication_state, quotas) are deliberately absent — they do not block a
-- delete, so naming them would only send an operator after rows that will
-- clean themselves up.
--
-- Rows come back for relations with a zero count too; the caller decides what
-- to do with those. tenant_storage_migrations holds its two buckets by a
-- trigger rather than RESTRICT (migration 135), and only in the states the
-- worker still drives (holding_states, migstate.HoldsBuckets): it is matched
-- on both columns, in those states, and reported once.
WITH target AS (
    SELECT b.id
    FROM buckets b
    JOIN storage_backends sb ON sb.id = b.backend_id
    WHERE sb.name = sqlc.arg('backend_name') AND b.name = sqlc.arg('bucket_name')
)
SELECT 'collections'::text AS relation, count(*)::bigint AS count, '{}'::text[] AS states
    FROM collections WHERE bucket_id IN (SELECT id FROM target)
UNION ALL
SELECT 'tenant_default_bindings'::text, count(*)::bigint, '{}'::text[]
    FROM tenant_default_bindings WHERE bucket_id IN (SELECT id FROM target)
UNION ALL
-- The state of each migration holding it, for the refusal to name with the
-- way out (admindomain.StorageMigrationHoldError).
SELECT 'tenant_storage_migrations'::text, count(*)::bigint,
       COALESCE(array_agg(state ORDER BY state), '{}')::text[]
    FROM tenant_storage_migrations
    WHERE (source_bucket_id IN (SELECT id FROM target)
           OR target_bucket_id IN (SELECT id FROM target))
      AND state = ANY(sqlc.arg('holding_states')::text[])
UNION ALL
SELECT 'multipart_uploads'::text, count(*)::bigint, '{}'::text[]
    FROM multipart_uploads WHERE bucket_id IN (SELECT id FROM target)
UNION ALL
-- Not the debts for the key a deleted object's upload URL could write
-- (writable_until, migration 139): they go with the bucket
-- (DropBucketUploadURLDebts), so they hold no delete of it. A version's bytes
-- (version_bytes, migration 169) hold a delete of the registration alone, as
-- that function keeps them: a delete on the backend takes them with it.
SELECT 'pending_purges'::text, count(*)::bigint, '{}'::text[]
    FROM pending_purges p JOIN buckets b ON b.id = p.bucket_id
    WHERE p.bucket_id IN (SELECT id FROM target)
      AND (p.writable_until IS NULL
           OR (p.version_bytes AND sqlc.arg('registration_only')::boolean
               AND b.provision_state NOT IN ('deleting', 'deletion_failed')))
UNION ALL
SELECT 'pending_multipart_aborts'::text, count(*)::bigint, '{}'::text[]
    FROM pending_multipart_aborts WHERE bucket_id IN (SELECT id FROM target)
UNION ALL
-- An object holds the bucket it is placed in and the one its upload URL is
-- anchored to (migration 132).
SELECT 'objects'::text, count(*)::bigint, '{}'::text[]
    FROM objects WHERE placement_bucket_id IN (SELECT id FROM target)
                    OR upload_bucket_id IN (SELECT id FROM target)
UNION ALL
-- A new version of an object whose upload URL is anchored to the bucket
-- (migration 155).
SELECT 'object_versions'::text, count(*)::bigint, '{}'::text[]
    FROM object_versions WHERE upload_bucket_id IN (SELECT id FROM target);
