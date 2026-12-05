## release/v0.7.0 — a new quota starts at the scope's stored usage

`SetQuota` on a tenant or a bucket that had no quota created the row with
`usage_total_bytes` and `usage_object_count` at 0, and both the response
and the upload check read that 0 until the usage reconciler's next tick. The
new row now starts at what the scope already stores — its `AVAILABLE`
objects, counted as the reconciler counts them. Updating an existing quota
keeps its stored usage, and the daily counters still start at 0.

A bucket's usage spans every tenant with a collection on it. A platform
admin's `SetQuota` counts all of them; a bucket admin's counts its own
tenant's objects, and the reconciler brings the row to the whole bucket on
its next tick.
