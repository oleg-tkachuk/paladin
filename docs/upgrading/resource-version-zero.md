## release/v0.11.0 — a `resource_version` of `0` is refused

- **Every RPC that changes or deletes an existing resource answers
  `InvalidArgument` to a `resource_version` below 1.** `"0"` passed the
  schema, which asks only for a non-empty value, and the store read a zero as
  "do not check", so the write overwrote a concurrent change and answered
  success.
- Pass the version the last read returned. A client that sent `"0"` to skip
  the check now has to read the resource first.
- `DeleteBucket` and `DeleteCollection` still delete without the check when
  `skip_version_check` is set.
- `SetQuota` and `TenantBudgetService/Set` are unchanged: there `"0"` asserts
  that no quota or budget exists yet, and is a conflict if one does.
