## release/v0.13.0 — a tenant without a quota is answered, not `NotFound`

- `GetQuota` for a tenant that never had a quota set answers a quota with no
  caps, no `usage` and `resource_version` `"0"`, the version `SetQuota` takes
  to create it. `NotFound` now means the tenant itself is not there. A client
  that read `NotFound` as "no quota" checks for version `"0"` instead.
- A bucket without a quota is still `NotFound`.
