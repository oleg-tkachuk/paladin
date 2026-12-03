-- Collection queries.

-- name: CreateCollection :exec
INSERT INTO collections (
    tenant_id, name, display_name, bucket_id,
    cedar_policy, lifecycle_rules, public_read, cache_control
) VALUES ($1, $2, $3, (SELECT b.id FROM buckets b
            JOIN storage_backends sb ON sb.id = b.backend_id
           WHERE sb.name = $4 AND b.name = $5), $6, $7, $8, $9);

-- name: GetCollection :one
-- Returns the backend and bucket by NAME alongside the row: callers build
-- resource names from this, and a resource name made of uuids would not
-- resolve back to anything a client can use.
SELECT sqlc.embed(collections),
       sb.name AS backend_name,
       b.name  AS bucket_name
FROM collections
JOIN buckets b           ON b.id = collections.bucket_id
JOIN storage_backends sb ON sb.id = b.backend_id
WHERE collections.tenant_id = $1 AND collections.name = $2;

-- name: UpdateCollection :execrows
-- expected_version=0 disables the OCC guard (force update).
UPDATE collections
SET display_name    = COALESCE(sqlc.narg('display_name'),    display_name),
    cedar_policy    = COALESCE(sqlc.narg('policy'),          cedar_policy),
    cedar_policy_hash = CASE WHEN sqlc.narg('policy') IS NULL
                             THEN cedar_policy_hash
                             ELSE sqlc.narg('policy_hash') END,
    lifecycle_rules = COALESCE(sqlc.narg('lifecycle_rules'), lifecycle_rules)
WHERE tenant_id = $1 AND name = $2
  AND (sqlc.arg('expected_version')::bigint = 0
       OR resource_version = sqlc.arg('expected_version')::bigint);

-- name: ListCollections :many
SELECT sqlc.embed(collections),
       sb.name AS backend_name,
       b.name  AS bucket_name
FROM collections
JOIN buckets b           ON b.id = collections.bucket_id
JOIN storage_backends sb ON sb.id = b.backend_id
-- tenant_id is optional: NULL lists every tenant's collections, which the
-- handler allows only a platform admin reading across tenants. Rows and the
-- cursor run in (tenant_id, name) order, so a page boundary between two
-- tenants loses nothing; within one tenant that is the name order.
WHERE (sqlc.narg('tenant_id')::uuid IS NULL
       OR collections.tenant_id = sqlc.narg('tenant_id')::uuid)
  -- The storage-first browser lists the collections bound to one
  -- (backend, bucket) pair; both NULL lists every bucket's.
  AND (sqlc.narg('on_backend')::text IS NULL OR sb.name = sqlc.narg('on_backend')::text)
  AND (sqlc.narg('on_bucket')::text IS NULL OR b.name = sqlc.narg('on_bucket')::text)
  AND (sqlc.narg('after_id')::text IS NULL
       OR (collections.tenant_id, collections.name)
          > (sqlc.narg('after_tenant')::uuid, sqlc.narg('after_id')::text))
  -- Pushdown hints from the caller's CEL filter (cel.ExtractPushdown).
  -- The full CEL program still runs over the fetched page, so a hint that is
  -- absent only widens the scan; see ListObjects for the contract.
  AND (sqlc.narg('name_in')::text[] IS NULL OR collections.name = ANY(sqlc.narg('name_in')::text[]))
  AND (sqlc.narg('name_like')::text IS NULL OR collections.name LIKE sqlc.narg('name_like')::text)
  AND (sqlc.narg('name_exclude')::text[] IS NULL OR coalesce(collections.name, '') NOT LIKE ALL(sqlc.narg('name_exclude')::text[]))
  AND (sqlc.narg('display_name_in')::text[] IS NULL OR collections.display_name = ANY(sqlc.narg('display_name_in')::text[]))
  AND (sqlc.narg('display_name_like')::text IS NULL OR collections.display_name LIKE sqlc.narg('display_name_like')::text)
  AND (sqlc.narg('display_name_exclude')::text[] IS NULL OR coalesce(collections.display_name, '') NOT LIKE ALL(sqlc.narg('display_name_exclude')::text[]))
  -- The derived `search` field, spelled to match cel.SearchText EXACTLY.
  -- ASCII-only folding via COLLATE "C" on both columns: Go's strings.ToLower
  -- and Postgres lower() are two Unicode implementations and may disagree, and
  -- a disagreement here drops a row the authoritative CEL pass accepts. See
  -- internal/filter/cel/searchtext.go.
  AND (sqlc.narg('search_like')::text IS NULL
       OR lower(collections.name COLLATE "C") || chr(10) || lower(coalesce(collections.display_name, '') COLLATE "C")
          LIKE sqlc.narg('search_like')::text)
  -- The same expression, which none of the exclusions may match.
  AND (sqlc.narg('search_exclude')::text[] IS NULL
       OR lower(collections.name COLLATE "C") || chr(10) || lower(coalesce(collections.display_name, '') COLLATE "C")
          NOT LIKE ALL(sqlc.narg('search_exclude')::text[]))
  -- `storage_backend` is the (backend, bucket) pair as collectionh renders it
  -- (collectionRow): the backend name, then "/" and the bucket name when
  -- there is one. Compared as that string, or a filter naming the pair
  -- matches no row the CEL pass would accept.
  AND (sqlc.narg('backend_in')::text[] IS NULL
       OR CASE WHEN b.name = '' THEN sb.name ELSE sb.name || '/' || b.name END
          = ANY(sqlc.narg('backend_in')::text[]))
  AND (sqlc.narg('backend_exclude')::text[] IS NULL
       OR CASE WHEN b.name = '' THEN sb.name ELSE sb.name || '/' || b.name END
          NOT LIKE ALL(sqlc.narg('backend_exclude')::text[]))
  -- Timestamp bounds. Strict `>` / `<` in the filter arrive here widened to
  -- their inclusive forms: the pushdown may only narrow, so an extra boundary
  -- row is free and a missing one is not.
  AND (sqlc.narg('created_at_gte')::timestamptz IS NULL
       OR collections.created_at >= sqlc.narg('created_at_gte')::timestamptz)
  AND (sqlc.narg('created_at_lte')::timestamptz IS NULL
       OR collections.created_at <= sqlc.narg('created_at_lte')::timestamptz)
ORDER BY collections.tenant_id, collections.name
LIMIT sqlc.arg('page_size');

-- name: BindCollectionToBucket :execrows
-- Atomically rebinds a collection to a different bucket. Tenancy is enforced
-- declaratively now: objects carry a composite FK to (tenant_id, id), so a
-- name cannot be moved under a bucket that would orphan them.
UPDATE collections
SET bucket_id = (SELECT b.id FROM buckets b
            JOIN storage_backends sb ON sb.id = b.backend_id
           WHERE sb.name = $3 AND b.name = $4)
WHERE collections.tenant_id = $1 AND collections.name = $2
  AND (sqlc.arg('expected_version')::bigint = 0
       OR resource_version = sqlc.arg('expected_version')::bigint);

-- name: DeleteCollection :execrows
DELETE FROM collections
WHERE tenant_id = $1 AND name = $2
  AND (sqlc.arg('expected_version')::bigint = 0
       OR resource_version = sqlc.arg('expected_version')::bigint);

-- name: GetEffectivePolicy :one
-- Returns tenant-inherited policy concatenated with the collection's own.
-- Order is: tenant policies first, then name — Cedar treats them as a single
-- policy set; ordering only affects diagnostic output.
SELECT t.inherited_cedar_policy AS tenant_policy,
       t.inherited_policy_hash  AS tenant_hash,
       b.cedar_policy           AS bucket_policy,
       b.cedar_policy_hash      AS bucket_hash
FROM tenants t
LEFT JOIN collections b
  ON b.tenant_id = t.id
 AND b.name = sqlc.narg('collection')::text
WHERE t.id = $1;
