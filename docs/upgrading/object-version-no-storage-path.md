## release/v0.5.0, sdk/python/v0.155.0, sdk/go/v0.155.0 — an object version no longer carries a storage path

- `ObjectVersion.storage_path` (field 5) is removed and reserved. It held the
  object's key, not a storage location: a version keeps no bytes of its own
  (ADR-0051). The path of an object's bytes is `Object.placement.storage_path`.
- A client that read the field gets an empty string from an older stub and a
  compile error from a regenerated one. JSON responses no longer include
  `storagePath` on a version.
- Migration 143 drops `object_versions.storage_path`.
- The console's version details no longer show an "S3 key" row.
