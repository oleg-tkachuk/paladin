## release/v0.14.0 — a bucket without a quota is answered, not `NotFound`

- `GetQuota` for a bucket that never had a quota set answers a quota with no
  caps, no `usage` and `resource_version` `"0"`, as it does for a tenant.
  `NotFound` now means the bucket itself is not there. A client that read
  `NotFound` as "no quota" checks for version `"0"` instead.
