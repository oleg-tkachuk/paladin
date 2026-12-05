## release/v0.7.0 — CreateBucket refuses configuration it does not write

`CreateBucket` ignored a bucket's `versioning`, `object_lock`,
`lifecycle_rules` and `replication` without a word: a bucket asked for with
versioning was created without it. A create that sets any of them to a
non-empty value is now refused with `invalid_argument`, naming the RPC that
sets it (`SetVersioning`, `SetObjectLock`, `SetLifecycleRules`,
`SetReplication`). Each has its own authorization and preconditions, so a
client creates the bucket first and then calls it. Empty values — an empty
message or list — are still accepted.
