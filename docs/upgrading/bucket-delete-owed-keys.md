## release/v0.11.0 — a bucket deleted soon after its objects no longer gets stuck

- `DeleteBucket` with `delete_on_backend` is accepted while the bucket still
  owes keys that hold no delete of it: what a deleted object's upload URL could
  write, and the bytes of its older versions. A store that refuses to delete a
  bucket with contents, as S3 does, answered `BucketNotEmpty`; the purge drainer
  pays nothing in a bucket being deleted, so the bucket stayed in
  `deletion_failed`. The bucket reconciler now deletes those keys before it
  deletes the bucket, without waiting for the upload URLs to expire.
- A bucket already stuck this way goes once `DeleteBucket` is called on it
  again, which starts its attempts over.
