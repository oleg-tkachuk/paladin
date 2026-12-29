## release/v0.11.0, sdk/python/v0.171.0, sdk/go/v0.171.0 — one call at a time per `Idempotency-Key`

- **Two overlapping calls with one `Idempotency-Key` no longer both run.** The
  one that arrives while the first is still running is answered `Unavailable`
  with `Retry-After: 1` and the new reason
  `ERROR_REASON_IDEMPOTENCY_KEY_IN_USE`. Retry with the same key: the answer
  is the first call's response. Both SDKs retry `Unavailable` by themselves
  when retries are on.
- **A response is replayed only to the caller it was given to.** The key alone
  let another user of the same tenant read it, past the policy check of the
  call. A service that retries under a different credential kind or subject
  runs the call again.
- **`DownloadObject`, `PresignDownload` and `PresignPart` ignore the key.**
  Each call signs a new URL, and is charged to the capability; the signed URLs
  are no longer stored for a day.
- Responses stored before the upgrade are not replayed after it: a retry that
  spans the upgrade runs the call again.
- Migration `168` adds the table `idempotency_reservations` and the nullable
  column `idempotency_keys.principal`.
