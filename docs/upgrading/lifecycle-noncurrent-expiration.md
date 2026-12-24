## release/v0.9.0 — a lifecycle rule deletes noncurrent versions

- `LifecycleRule` gains a `noncurrent_expiration` action: `after`, the time
  since a version stopped being current, and `keep_newest`, the most recent
  noncurrent versions kept whatever their age (at most 100). The lifecycle
  worker deletes the versions it expires with their bytes, announcing each
  as `paladin.object.version_deleted` with `source: lifecycle`, and leaves
  delete markers, locked versions and the versions of objects in the trash
  alone. A public bucket takes this action, unlike `expiration`.
- Migration 161 adds `object_versions.noncurrent_since`. Every version
  that is not current when it runs is dated at the migration, so a rule
  counts the age of the history that exists today from the upgrade, not
  from when each version was replaced.
- A client that builds `LifecycleRule` from its own copy of the contract
  sees the new `oneof` member as an unknown field until it regenerates; the
  console and both SDKs carry it.
