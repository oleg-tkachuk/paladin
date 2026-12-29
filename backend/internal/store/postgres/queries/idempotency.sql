-- Idempotency-key queries. Scoped per (tenant, rpc method, principal, key).

-- name: GetIdempotencyKey :one
-- LIMIT 1 keeps this :one-safe even if two concurrent first-writers raced
-- and each inserted a row (they differ only in expires_at — see Put). The
-- freshest live row wins; the loser ages out with its partition.
SELECT tenant_id, method, key, response, response_sha, request_hash, created_at, expires_at
FROM idempotency_keys
WHERE tenant_id = @tenant_id AND method = @method
  AND principal = @principal::text AND key = @key
  AND expires_at > now()
ORDER BY expires_at DESC
LIMIT 1;

-- name: ReserveIdempotencyKey :execrows
-- One row means the caller holds the key; none, that another call does. A
-- lapsed reservation is taken over: its replica died before releasing it.
INSERT INTO idempotency_reservations (tenant_id, method, principal, key, holder, expires_at)
VALUES (@tenant_id, @method, @principal, @key, @holder, now() + @ttl::interval)
ON CONFLICT (tenant_id, method, principal, key) DO UPDATE
  SET holder = EXCLUDED.holder, expires_at = EXCLUDED.expires_at
  WHERE idempotency_reservations.expires_at <= now();

-- name: ReleaseIdempotencyKey :exec
DELETE FROM idempotency_reservations
WHERE tenant_id = @tenant_id AND method = @method
  AND principal = @principal AND key = @key AND holder = @holder;

-- name: PurgeExpiredIdempotencyReservations :execrows
-- What a replica that died left behind, when no retry took it over.
DELETE FROM idempotency_reservations WHERE expires_at < now();

-- name: PutIdempotencyKey :exec
-- Releases the holder's reservation in the same statement, so a waiting retry
-- sees either the reservation or the response, never neither.
--
-- The ON CONFLICT target MUST match a real unique constraint.
-- `001_initial_schema.sql` range-partitions this table on expires_at, so its
-- unique key is (tenant_id, method, key, expires_at) — a partitioned
-- table requires the partition key in every unique constraint, so a
-- 3-column (tenant, method, key) constraint cannot exist. Targeting the old 3-column tuple raised
-- 42P10 ("no unique or exclusion constraint matching the ON CONFLICT") on
-- EVERY write; the interceptor swallowed that error, so memoization silently
-- never happened and admin double-submits duplicated resources (FR-008).
--
-- We target that full unique key with DO NOTHING. The interceptor's
-- Get-before-Put already short-circuits sequential retries (the common double-submit /
-- auto-retry case), so Put runs only on a genuine cache miss; DO NOTHING is
-- just a safety net for the astronomically-rare same-instant exact-key race.
-- A retried Create after the prior row's TTL lapsed lands a fresh row (new
-- expires_at, new partition); GetIdempotencyKey filters the expired one and
-- the daily DROP PARTITION reclaims it — so the old expired-overwrite
-- DO UPDATE is no longer needed.
WITH released AS (
  DELETE FROM idempotency_reservations AS r
  WHERE r.tenant_id = @tenant_id AND r.method = @method
    AND r.principal = @principal::text AND r.key = @key AND r.holder = @holder
)
INSERT INTO idempotency_keys (tenant_id, method, principal, key, response, response_sha, request_hash, expires_at)
VALUES (@tenant_id, @method, @principal::text, @key, @response, @response_sha, @request_hash, @expires_at)
ON CONFLICT (tenant_id, method, key, expires_at) DO NOTHING;

-- name: PurgeExpiredIdempotencyKeys :execrows
-- Bounded batch (10k). Worker loops until result is 0. Partitioned, so a row is
-- matched by (tableoid, ctid), as in PurgeAuditOlderThan.
DELETE FROM idempotency_keys
WHERE idempotency_keys.expires_at < now()
  AND (tableoid, ctid) IN (
    SELECT ik.tableoid, ik.ctid FROM idempotency_keys AS ik
    WHERE ik.expires_at < now()
    ORDER BY ik.expires_at
    LIMIT 10000
);
