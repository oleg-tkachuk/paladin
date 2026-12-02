## release/v0.5.0 — operators see and redrive a bucket's failed replicas

- `BucketService.ListFailedReplicas` lists a bucket's failed replicas: the
  objects whose last copy to the replication destination (or, for a purged
  object, the delete of its replica) failed and that are still waiting to be
  tried. Each carries its tenant, collection and key, its failed attempts,
  the last error as the storage backend reported it, its next attempt, and
  whether a worker is trying it now. Paged by `page`, filtered by CEL over
  the new `FailedReplica` schema, narrowed by `tenant_id`.
- `BucketService.RedriveReplicas` makes one failed replica, or every failed
  replica of the bucket (`all_failed: true`), due now instead of at the end
  of its backoff of up to six hours. A replica that is not failed is left
  alone, so a redrive can be repeated; the answer counts the replicas made
  due. A bucket with replication off or naming no destination refuses it
  with `FAILED_PRECONDITION`.
- Both are for `platform.admin` and `bucket.admin` only: listing takes
  `ReadBucket` on the bucket, a redrive `ConfigureReplication`.
- The console's bucket Replication tab, a placeholder until now, shows the
  bucket's replication settings and its failed replicas, with a Redrive for
  each and for all of them, each asked for in a confirmation first.
- Migration `140` builds a partial index on the failed rows of
  `object_replicas`, concurrently.
