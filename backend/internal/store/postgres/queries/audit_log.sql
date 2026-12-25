-- name: InsertAuditEntry :exec
INSERT INTO audit_log (
    id, at, actor_subject, actor_tenant_id, actor_audience,
    action, resource_name, request_id, source_ip,
    request_json, error_message, capability_id,
    resource_tenant_id, relayed_by, user_agent,
    state_before_json, state_after_json
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17);

-- name: GetAuditEntry :one
SELECT sqlc.embed(audit_log)
FROM audit_log
WHERE id = $1;

-- name: PurgeAuditOlderThan :execrows
-- Deletes audit_log rows older than the cutoff in batches of 10k. The
-- worker calls this in a loop until it returns 0 — keeps each statement
-- bounded so a long-overdue first-run doesn't lock the table for minutes
-- and bloat WAL with one giant DELETE. ctid-batched form is the canonical
-- Postgres pattern; idiom-equivalent to MySQL's `DELETE ... LIMIT`.
-- The inner SELECT aliases the table (`AS al`) and qualifies its column
-- references. Postgres parses the unaliased form fine — the column
-- unambiguously belongs to the inner FROM scope — but sqlc's parser
-- treats it as ambiguous and errors out at codegen.
-- The table is partitioned and a ctid is unique only within one partition, so
-- a row is matched by (tableoid, ctid): ctid alone also deletes the current
-- row at the same position of another partition. The outer cutoff lets Postgres
-- prune the partitions that hold only current rows.
DELETE FROM audit_log
WHERE audit_log.at < $1
  AND (tableoid, ctid) IN (
    SELECT al.tableoid, al.ctid FROM audit_log AS al
    WHERE al.at < $1
    ORDER BY al.at
    LIMIT 10000
);

-- name: ListAuditEntries :many
-- One page of the log in the order the caller names: list_audit_entry_ids
-- (086) applies the predicates, the order and the keyset on (field, id); this
-- reads those rows. ANY() keeps no order, so the caller sorts them by the
-- same key.
--
-- The action_eq / action_prefix / at_gte / at_lte predicates and the column
-- hints (148) are populated by audith.applyAuditPushdown from the conjuncts
-- of the caller's CEL filter the shared pushdown recognises. The full CEL program ALWAYS
-- still runs in-memory after this fetch, so pushdown only narrows the
-- candidate set; correctness lives in the handler, not in this WHERE clause.
SELECT sqlc.embed(audit_log)
FROM audit_log
WHERE id = ANY (ARRAY(
        SELECT list_audit_entry_ids(
            sqlc.narg('actor_subject')::text,
            sqlc.narg('actor_tenant_id')::uuid,
            sqlc.narg('trail_tenant_id')::uuid,
            sqlc.narg('action_eq')::text,
            sqlc.narg('action_prefix')::text,
            sqlc.narg('at_gte')::timestamptz,
            sqlc.narg('at_lte')::timestamptz,
            sqlc.narg('audiences')::text[],
            sqlc.narg('is_error')::boolean,
            sqlc.narg('services')::text[],
            sqlc.arg('order_by')::text,
            sqlc.arg('sort_desc')::boolean,
            sqlc.narg('after_value')::text,
            sqlc.narg('after_id')::uuid,
            sqlc.arg('page_size')::integer,
            sqlc.narg('in_columns')::text[],
            sqlc.narg('in_values')::text[],
            sqlc.narg('like_columns')::text[],
            sqlc.narg('like_patterns')::text[],
            sqlc.narg('exclude_columns')::text[],
            sqlc.narg('exclude_patterns')::text[])));

-- name: CountAuditByAudience :many
-- How many entries of a listing came in on each plane: list_audit_entry_ids'
-- predicates (100, 148), without its order or cursor, grouped. The caller leaves
-- out the plane facet's own choices, so each count says what choosing that
-- plane gives.
SELECT actor_audience AS value, count(*)::bigint AS count
FROM audit_log
WHERE (sqlc.narg('actor_subject')::text IS NULL OR actor_subject = sqlc.narg('actor_subject')::text)
  AND (sqlc.narg('actor_tenant_id')::uuid IS NULL OR actor_tenant_id = sqlc.narg('actor_tenant_id')::uuid)
  AND (sqlc.narg('trail_tenant_id')::uuid IS NULL
       OR actor_tenant_id = sqlc.narg('trail_tenant_id')::uuid
       OR resource_tenant_id = sqlc.narg('trail_tenant_id')::uuid)
  AND (sqlc.narg('action_eq')::text IS NULL OR action = sqlc.narg('action_eq')::text)
  AND (sqlc.narg('action_prefix')::text IS NULL OR action LIKE sqlc.narg('action_prefix')::text)
  AND (sqlc.narg('at_gte')::timestamptz IS NULL OR at >= sqlc.narg('at_gte')::timestamptz)
  AND (sqlc.narg('at_lte')::timestamptz IS NULL OR at <= sqlc.narg('at_lte')::timestamptz)
  AND (sqlc.narg('audiences')::text[] IS NULL OR actor_audience = ANY(sqlc.narg('audiences')::text[]))
  AND (sqlc.narg('is_error')::boolean IS NULL OR (COALESCE(error_message, '') <> '') = sqlc.narg('is_error')::boolean)
  AND (sqlc.narg('services')::text[] IS NULL OR audit_service(action) = ANY(sqlc.narg('services')::text[]))
  -- Called only with hints to apply: it reads the whole row, so a count
  -- with no filter must not pay for it on every entry.
  AND ((sqlc.narg('in_columns')::text[] IS NULL
        AND sqlc.narg('like_columns')::text[] IS NULL
        AND sqlc.narg('exclude_columns')::text[] IS NULL)
       OR audit_entry_hints_hold(audit_log,
            sqlc.narg('in_columns')::text[], sqlc.narg('in_values')::text[],
            sqlc.narg('like_columns')::text[], sqlc.narg('like_patterns')::text[],
            sqlc.narg('exclude_columns')::text[], sqlc.narg('exclude_patterns')::text[]))
GROUP BY actor_audience;

-- name: CountAuditByOutcome :many
-- As CountAuditByAudience, by whether the call failed.
SELECT (COALESCE(error_message, '') <> '')::boolean AS is_error, count(*)::bigint AS count
FROM audit_log
WHERE (sqlc.narg('actor_subject')::text IS NULL OR actor_subject = sqlc.narg('actor_subject')::text)
  AND (sqlc.narg('actor_tenant_id')::uuid IS NULL OR actor_tenant_id = sqlc.narg('actor_tenant_id')::uuid)
  AND (sqlc.narg('trail_tenant_id')::uuid IS NULL
       OR actor_tenant_id = sqlc.narg('trail_tenant_id')::uuid
       OR resource_tenant_id = sqlc.narg('trail_tenant_id')::uuid)
  AND (sqlc.narg('action_eq')::text IS NULL OR action = sqlc.narg('action_eq')::text)
  AND (sqlc.narg('action_prefix')::text IS NULL OR action LIKE sqlc.narg('action_prefix')::text)
  AND (sqlc.narg('at_gte')::timestamptz IS NULL OR at >= sqlc.narg('at_gte')::timestamptz)
  AND (sqlc.narg('at_lte')::timestamptz IS NULL OR at <= sqlc.narg('at_lte')::timestamptz)
  AND (sqlc.narg('audiences')::text[] IS NULL OR actor_audience = ANY(sqlc.narg('audiences')::text[]))
  AND (sqlc.narg('is_error')::boolean IS NULL OR (COALESCE(error_message, '') <> '') = sqlc.narg('is_error')::boolean)
  AND (sqlc.narg('services')::text[] IS NULL OR audit_service(action) = ANY(sqlc.narg('services')::text[]))
  -- Called only with hints to apply: it reads the whole row, so a count
  -- with no filter must not pay for it on every entry.
  AND ((sqlc.narg('in_columns')::text[] IS NULL
        AND sqlc.narg('like_columns')::text[] IS NULL
        AND sqlc.narg('exclude_columns')::text[] IS NULL)
       OR audit_entry_hints_hold(audit_log,
            sqlc.narg('in_columns')::text[], sqlc.narg('in_values')::text[],
            sqlc.narg('like_columns')::text[], sqlc.narg('like_patterns')::text[],
            sqlc.narg('exclude_columns')::text[], sqlc.narg('exclude_patterns')::text[]))
GROUP BY 1;

-- name: CountAuditByService :many
-- As CountAuditByAudience, by the service called (audit_service).
SELECT audit_service(action)::text AS value, count(*)::bigint AS count
FROM audit_log
WHERE (sqlc.narg('actor_subject')::text IS NULL OR actor_subject = sqlc.narg('actor_subject')::text)
  AND (sqlc.narg('actor_tenant_id')::uuid IS NULL OR actor_tenant_id = sqlc.narg('actor_tenant_id')::uuid)
  AND (sqlc.narg('trail_tenant_id')::uuid IS NULL
       OR actor_tenant_id = sqlc.narg('trail_tenant_id')::uuid
       OR resource_tenant_id = sqlc.narg('trail_tenant_id')::uuid)
  AND (sqlc.narg('action_eq')::text IS NULL OR action = sqlc.narg('action_eq')::text)
  AND (sqlc.narg('action_prefix')::text IS NULL OR action LIKE sqlc.narg('action_prefix')::text)
  AND (sqlc.narg('at_gte')::timestamptz IS NULL OR at >= sqlc.narg('at_gte')::timestamptz)
  AND (sqlc.narg('at_lte')::timestamptz IS NULL OR at <= sqlc.narg('at_lte')::timestamptz)
  AND (sqlc.narg('audiences')::text[] IS NULL OR actor_audience = ANY(sqlc.narg('audiences')::text[]))
  AND (sqlc.narg('is_error')::boolean IS NULL OR (COALESCE(error_message, '') <> '') = sqlc.narg('is_error')::boolean)
  AND (sqlc.narg('services')::text[] IS NULL OR audit_service(action) = ANY(sqlc.narg('services')::text[]))
  -- Called only with hints to apply: it reads the whole row, so a count
  -- with no filter must not pay for it on every entry.
  AND ((sqlc.narg('in_columns')::text[] IS NULL
        AND sqlc.narg('like_columns')::text[] IS NULL
        AND sqlc.narg('exclude_columns')::text[] IS NULL)
       OR audit_entry_hints_hold(audit_log,
            sqlc.narg('in_columns')::text[], sqlc.narg('in_values')::text[],
            sqlc.narg('like_columns')::text[], sqlc.narg('like_patterns')::text[],
            sqlc.narg('exclude_columns')::text[], sqlc.narg('exclude_patterns')::text[]))
GROUP BY 1;
