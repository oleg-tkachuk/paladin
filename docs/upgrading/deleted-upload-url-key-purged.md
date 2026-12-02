## release/v0.5.0 — a deleted object's upload URL no longer leaves bytes behind

- Deleting an object whose upload URL is still valid — a permanent delete, the
  trash emptying, or `CompleteObject` discarding an upload whose bytes broke
  its registration — now records a purge debt for that URL's key, due once the
  URL has expired by `worker.jobs.reconciler.write_settle_grace`. The purge
  drainer then deletes whatever the URL wrote after the delete, unless a newer
  object owns the key in that bucket. Migration 139 adds
  `pending_purges.writable_until` and the trigger that records it.
- Such a debt announces nothing: `paladin.object.purged` still fires once per
  purged object, from the object's own debt.
- These debts do not hold a bucket: `DeleteBucket` neither counts nor
  refuses on them, and the bucket's delete removes them, logging how many.
  What a URL signed for the bucket writes after that is the operator's, like
  the rest of the bucket's contents. A debt for an object's own bytes still
  refuses the delete, as before.
- The purge drainer now reads `worker.jobs.reconciler.write_settle_grace`,
  and has to run (`worker.jobs.purge_drain.interval`, on by default): every
  discarded upload, multipart abort and failed copy now leaves a debt too, and
  with the drainer off they accumulate and hold their buckets.
