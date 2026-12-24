## release/v0.9.0 — a multipart upload to an existing key makes a new version

- In a bucket with versioning on, `InitiateMultipartUpload` to a key that
  exists no longer answers `ALREADY_EXISTS` for an `AVAILABLE` object: it
  opens the upload of a new version under a key of its own. The `upload_id`
  names the version; `PresignPart`, `ListParts`,
  `CompleteMultipartUpload` and `AbortMultipartUpload` take it as before.
  The completed version is current and serves `DownloadObject`.
- Aborting the upload, or its expiry, discards the version and leaves the
  object as it was. Such an upload is refused `FAILED_PRECONDITION` while
  the collection is bound to another bucket than the one the object's bytes
  are in; in a bucket with versioning off it still answers `ALREADY_EXISTS`.
- Migrations 158 to 160 add `multipart_uploads.version_id`, which a
  discarded version's session is deleted with, owing its storage upload's
  abort, and an index on it.
