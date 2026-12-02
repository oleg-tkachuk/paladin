## release/v0.5.0 — a bucket cannot replicate into itself

- `SetReplication` refuses a `replication.destination_bucket` naming the
  bucket itself, with `INVALID_ARGUMENT`. The worker copied each object onto
  its own key, and deleted a copy that did not match, the source's bytes
  with it. A bucket already set so keeps the setting until it is changed:
  check each bucket with `replication.enabled` and point it elsewhere.
