## release/v0.9.0 — an upload to an existing key makes a new version

- In a bucket with versioning on, `UploadObject` to a key that exists no
  longer answers `ALREADY_EXISTS` for an `AVAILABLE` object: it signs the
  URL for a new version under a key of its own and answers its id in
  `UploadObjectResponse.version_id`. Pass it back in
  `CompleteObjectRequest.version_id`; the storage event at that key, or the
  reconciler once the URL has expired, promotes it too. The promoted version
  is current and serves `DownloadObject`.
- Such an upload is refused `FAILED_PRECONDITION` while the collection is
  bound to another bucket than the one the object's bytes are in.
  In a bucket with versioning off, an upload without `replace_existing`
  still answers `ALREADY_EXISTS`.
- Migrations 155 to 157 add `state`, `presign_expires_at`,
  `upload_bucket_id` and `sequencer` to `object_versions`, an index on
  pending versions, and purge debts for the keys of an object's other
  versions when it is deleted.
