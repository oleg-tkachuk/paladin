-- A bucket's failed replicas as the admin API reads and redrives them
-- (ADR-0050). These run on the admin plane's pool, under row-level security:
-- a listing asks across tenants (auth.WithCrossTenantRead), a redrive acts as
-- the tenant whose rows it writes (auth.WithActingTenant).
--
-- A failed replica is a row whose last attempt failed and that is still due:
-- attempts > 0 AND next_attempt_at IS NOT NULL. RetryReplica sets both, with
-- last_error; a success, a settle and every write's trigger clear attempts,
-- and a success or a settle clears next_attempt_at. object_replicas_failed_idx
-- (migration 140) holds exactly these rows.

-- name: ListFailedReplicas :many
-- One page of the bucket's failed replicas, by tenant, collection and key,
-- after the cursor's location (none: from the first). in_flight is a row a
-- worker holds the claim on now.
SELECT r.tenant_id, r.collection_name, r.path, r.attempts, r.last_error,
       r.next_attempt_at, r.updated_at,
       (r.claimed_until IS NOT NULL AND r.claimed_until > now())::bool AS in_flight
  FROM object_replicas r
  JOIN buckets b           ON b.id = r.source_bucket_id
  JOIN storage_backends sb ON sb.id = b.backend_id
 WHERE sb.name = sqlc.arg('backend_name') AND b.name = sqlc.arg('bucket_name')
   AND r.attempts > 0 AND r.next_attempt_at IS NOT NULL
   AND (sqlc.narg('tenant_id')::uuid IS NULL OR r.tenant_id = sqlc.narg('tenant_id')::uuid)
   AND (sqlc.narg('after_tenant_id')::uuid IS NULL
        OR (r.tenant_id, r.collection_name, r.path)
           > (sqlc.narg('after_tenant_id')::uuid, sqlc.arg('after_collection')::text, sqlc.arg('after_path')::text))
   -- The filter's int and timestamp bounds (FailedReplicaSchema), read from
   -- the row this statement returns and the handler's CEL pass then judges.
   -- Int bounds arrive exact, timestamp ones widened to inclusive; bigint, so
   -- a bound past int32 compares rather than failing the cast.
   AND (sqlc.narg('attempts_gte')::bigint IS NULL OR r.attempts >= sqlc.narg('attempts_gte')::bigint)
   AND (sqlc.narg('attempts_lte')::bigint IS NULL OR r.attempts <= sqlc.narg('attempts_lte')::bigint)
   AND (sqlc.narg('updated_at_gte')::timestamptz IS NULL OR r.updated_at >= sqlc.narg('updated_at_gte')::timestamptz)
   AND (sqlc.narg('updated_at_lte')::timestamptz IS NULL OR r.updated_at <= sqlc.narg('updated_at_lte')::timestamptz)
   AND (sqlc.narg('next_attempt_at_gte')::timestamptz IS NULL
        OR r.next_attempt_at >= sqlc.narg('next_attempt_at_gte')::timestamptz)
   AND (sqlc.narg('next_attempt_at_lte')::timestamptz IS NULL
        OR r.next_attempt_at <= sqlc.narg('next_attempt_at_lte')::timestamptz)
 ORDER BY r.tenant_id, r.collection_name, r.path
 LIMIT sqlc.arg('page_limit');

-- name: FailedReplicaTenants :many
-- The tenants with a failed replica in the bucket: whom a redrive of all of
-- them acts as, one tenant at a time.
SELECT DISTINCT r.tenant_id
  FROM object_replicas r
  JOIN buckets b           ON b.id = r.source_bucket_id
  JOIN storage_backends sb ON sb.id = b.backend_id
 WHERE sb.name = sqlc.arg('backend_name') AND b.name = sqlc.arg('bucket_name')
   AND r.attempts > 0 AND r.next_attempt_at IS NOT NULL
 ORDER BY r.tenant_id;

-- name: RedriveFailedReplicas :execrows
-- Makes one tenant's failed replicas in the bucket due now. Bumping the
-- generation, as a write's trigger does, keeps the redrive from a worker
-- holding the row's claim: its outcome at the old generation records what it
-- did but leaves the row due, so the redrive is never overwritten by a
-- backoff. attempts and last_error stay until that outcome. No SKIP LOCKED: a
-- row a claim or an outcome is writing is waited for and its predicate read
-- again, so a row just copied is left alone and one just failed is redriven.
UPDATE object_replicas r
   SET generation      = r.generation + 1,
       next_attempt_at = now(),
       updated_at      = now()
  FROM buckets b, storage_backends sb
 WHERE b.id = r.source_bucket_id AND sb.id = b.backend_id
   AND sb.name = sqlc.arg('backend_name') AND b.name = sqlc.arg('bucket_name')
   AND r.tenant_id = sqlc.arg('tenant_id')
   AND r.attempts > 0 AND r.next_attempt_at IS NOT NULL;

-- name: RedriveFailedReplica :execrows
-- RedriveFailedReplicas for the one replica at a location; zero rows when it
-- is not failed.
UPDATE object_replicas r
   SET generation      = r.generation + 1,
       next_attempt_at = now(),
       updated_at      = now()
  FROM buckets b, storage_backends sb
 WHERE b.id = r.source_bucket_id AND sb.id = b.backend_id
   AND sb.name = sqlc.arg('backend_name') AND b.name = sqlc.arg('bucket_name')
   AND r.tenant_id = sqlc.arg('tenant_id')
   AND r.collection_name = sqlc.arg('collection_name') AND r.path = sqlc.arg('path')
   AND r.attempts > 0 AND r.next_attempt_at IS NOT NULL;
