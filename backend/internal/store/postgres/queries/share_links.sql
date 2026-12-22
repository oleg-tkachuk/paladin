-- Share links (internal/sharelink, ADR-0053). The secret is never stored:
-- secret_hash is its SHA-256. A link's state is read from its row:
-- revoked, then orphaned, then exhausted, then expired, else active.

-- name: InsertShareRoot :exec
INSERT INTO share_roots (capability_id, tenant_id, created_at, expires_at)
VALUES (sqlc.arg('capability_id'), sqlc.arg('tenant_id'), sqlc.arg('created_at'), sqlc.arg('expires_at'));

-- name: CurrentShareRoot :one
-- The tenant's newest root still good for at least min_expires_at.
SELECT capability_id, tenant_id, created_at, expires_at
FROM   share_roots
WHERE  tenant_id = sqlc.arg('tenant_id') AND expires_at >= sqlc.arg('min_expires_at')
ORDER  BY expires_at DESC
LIMIT  1;

-- name: LockShareRoots :exec
-- Serialises the creation of a tenant's next root.
SELECT pg_advisory_xact_lock(hashtextextended('share_roots:' || sqlc.arg('tenant_id')::text, 0));

-- name: InsertShareLink :exec
INSERT INTO share_links (
    id, tenant_id, collection_id, object_id, version_id, bytes_written_at,
    capability_id, root_capability_id, parent_capability_id, secret_hash,
    created_by, created_at, expires_at, max_downloads, source_ip_cidr,
    content_disposition, note
) VALUES (
    sqlc.arg('id'), sqlc.arg('tenant_id'), sqlc.arg('collection_id'), sqlc.arg('object_id'),
    sqlc.narg('version_id'), sqlc.narg('bytes_written_at'),
    sqlc.arg('capability_id'), sqlc.arg('root_capability_id'), sqlc.narg('parent_capability_id'),
    sqlc.arg('secret_hash'), sqlc.arg('created_by'), sqlc.arg('created_at'), sqlc.arg('expires_at'),
    sqlc.narg('max_downloads'), sqlc.arg('source_ip_cidr'), sqlc.arg('content_disposition'), sqlc.arg('note')
);

-- name: ShareLinkTenant :one
-- Reached before any tenant is known, by a redemption: the tenant of one
-- link, through a SECURITY DEFINER function (151). NULL for no such link.
SELECT share_link_tenant(sqlc.arg('id'))::uuid AS tenant_id;

-- name: GetShareLink :one
SELECT l.*, c.name AS collection_name, o.path AS object_path,
       o.current_version_id AS object_current_version_id
FROM   share_links l
JOIN   collections c ON c.id = l.collection_id
JOIN   objects o     ON o.id = l.object_id
WHERE  l.id = sqlc.arg('id');

-- name: ListShareLinks :many
-- Newest first, keyset on (created_at, id). Each state filter is optional;
-- any_state keeps all.
SELECT l.*, c.name AS collection_name, o.path AS object_path,
       o.current_version_id AS object_current_version_id
FROM   share_links l
JOIN   collections c ON c.id = l.collection_id
JOIN   objects o     ON o.id = l.object_id
WHERE  l.tenant_id = sqlc.arg('tenant_id')
  AND  (sqlc.narg('collection')::text IS NULL OR c.name = sqlc.narg('collection'))
  AND  (sqlc.narg('object_id')::uuid IS NULL OR l.object_id = sqlc.narg('object_id'))
  AND  (sqlc.narg('after_created_at')::timestamptz IS NULL
        OR (l.created_at, l.id) < (sqlc.narg('after_created_at'), sqlc.narg('after_id')::uuid))
  AND  (sqlc.arg('any_state')::boolean
        OR (sqlc.arg('want_revoked')::boolean   AND l.revoked_at IS NOT NULL)
        OR (sqlc.arg('want_orphaned')::boolean  AND l.revoked_at IS NULL AND l.orphaned_at IS NOT NULL)
        OR (sqlc.arg('want_exhausted')::boolean AND l.revoked_at IS NULL AND l.orphaned_at IS NULL
                                                AND l.exhausted_at IS NOT NULL)
        OR (sqlc.arg('want_expired')::boolean   AND l.revoked_at IS NULL AND l.orphaned_at IS NULL
                                                AND l.exhausted_at IS NULL AND l.expires_at <= sqlc.arg('now'))
        OR (sqlc.arg('want_active')::boolean    AND l.revoked_at IS NULL AND l.orphaned_at IS NULL
                                                AND l.exhausted_at IS NULL AND l.expires_at > sqlc.arg('now')))
ORDER  BY l.created_at DESC, l.id DESC
LIMIT  sqlc.arg('lim');

-- name: CountLiveShareLinks :one
-- What the share_links_active quota counts, and the tenant's own ceiling on
-- it: NULL when its quota sets none.
SELECT (SELECT count(*)
          FROM share_links l
         WHERE l.tenant_id = sqlc.arg('tenant_id')
           AND l.revoked_at IS NULL AND l.orphaned_at IS NULL AND l.exhausted_at IS NULL
           AND l.expires_at > sqlc.arg('now'))::bigint AS live,
       (SELECT q.max_share_links_active
          FROM quotas q
         WHERE q.tenant_id = sqlc.arg('tenant_id')) AS ceiling;

-- name: RevokeShareLink :one
-- Idempotent: a link already revoked keeps its revoked_at and reason.
UPDATE share_links
SET    revoked_at = COALESCE(revoked_at, sqlc.arg('now')),
       revoke_reason = COALESCE(revoke_reason, sqlc.arg('reason'))
WHERE  id = sqlc.arg('id')
RETURNING id, capability_id, revoked_at, revoke_reason;

-- name: ShareLinksUnderCapabilities :many
-- The live links made under, or from, any of the capabilities named, in
-- every tenant: what a revocation of them cascades to. Run as a cross-tenant
-- read; the revoke that follows runs scoped to each link's tenant.
SELECT id, tenant_id, capability_id,
       (root_capability_id = ANY(sqlc.arg('ids')::uuid[]))::boolean AS by_root
FROM   share_links
WHERE  revoked_at IS NULL
  AND  (parent_capability_id = ANY(sqlc.arg('ids')::uuid[])
        OR root_capability_id = ANY(sqlc.arg('ids')::uuid[]));

-- name: MarkShareLinkOrphaned :exec
UPDATE share_links SET orphaned_at = COALESCE(orphaned_at, sqlc.arg('now'))
WHERE  id = sqlc.arg('id');

-- name: MarkShareLinkExhausted :one
-- True the first time only, so the exhausted event is sent once.
UPDATE share_links SET exhausted_at = sqlc.arg('now')
WHERE  id = sqlc.arg('id') AND exhausted_at IS NULL
RETURNING true AS marked;

-- name: ShareLinkObject :one
-- What a redemption checks the pinned object against: still there, not
-- tainted, and the pinned version if it asks for one, found only while
-- that version is AVAILABLE with bytes (ADR-0054).
SELECT o.state, o.current_version_id, o.bytes_written_at, o.taint, o.collection_id,
       o.content_type, o.size_bytes, o.path, o.storage_key, o.etag, c.name AS collection_name,
       v.id AS pinned_version_id, v.storage_key AS pinned_storage_key, v.etag AS pinned_etag,
       v.size_bytes AS pinned_size_bytes, v.content_type AS pinned_content_type
FROM   objects o
JOIN   collections c ON c.id = o.collection_id
LEFT JOIN object_versions v
       ON v.id = sqlc.narg('version_id') AND v.object_id = o.id
      AND v.state = 'AVAILABLE' AND NOT v.is_delete_marker
WHERE  o.id = sqlc.arg('object_id');

-- name: InsertShareLinkSession :exec
INSERT INTO share_link_sessions (id, tenant_id, share_link_id, token_hash, created_at, expires_at)
VALUES (sqlc.arg('id'), sqlc.arg('tenant_id'), sqlc.arg('share_link_id'), sqlc.arg('token_hash'),
        sqlc.arg('created_at'), sqlc.arg('expires_at'));

-- name: LiveShareLinkSession :one
SELECT id FROM share_link_sessions
WHERE  share_link_id = sqlc.arg('share_link_id') AND token_hash = sqlc.arg('token_hash')
  AND  expires_at > sqlc.arg('now');

-- name: DeleteExpiredShareLinkSessions :exec
-- Run before a link starts a session: its own ended sessions go.
DELETE FROM share_link_sessions
WHERE  share_link_id = sqlc.arg('share_link_id') AND expires_at <= sqlc.arg('now');
