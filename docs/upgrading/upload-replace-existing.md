## release/v0.9.0 — an upload can replace an object in a bucket without versioning

- `UploadObjectRequest.replace_existing` and
  `InitiateMultipartUploadRequest.replace_existing` (new) replace the
  object at the key in a bucket with versioning off. The answer carries a
  `version_id`, which `CompleteObject` takes back; the completion deletes
  the bytes the object read as, owes their key to the purge drainer and
  announces `paladin.object.version_deleted` with source `upload`. The
  storage event and the reconciler finish an upload that is never
  completed the same way.
- A replace is authorized as a write and a delete of the object, and is
  refused as `FailedPrecondition` while the object's current version is
  under retention or a legal hold, at the upload and again at its
  completion. An object in the trash, or with an upload in flight, still
  answers `already_exists`. In a bucket with versioning on the flag
  changes nothing: an upload to a taken key makes a version anyway, and
  versioning turned on before the completion keeps the old version.
- A share link on the replaced bytes goes `ORPHANED` with the replace.
- The Go SDK's `UploadInput.ReplaceExisting` and `MultipartInput.ReplaceExisting`,
  and the Python SDK's `replace_existing` on `upload`, `aupload`,
  `begin_multipart` and `abegin_multipart`, ask for it.
- Both SDKs now complete an upload the server answered as a new version
  with its `version_id`; an upload to a taken key in a versioned bucket
  used to complete nothing and wait for the reconciler. A retried PUT of a
  new version goes through the URL first signed, since a version's URL is
  never presigned again: past its expiry the upload fails with
  `ErrVersionURLExpired` (Go) or `VersionURLExpiredError` (Python).
- The MCP tool `paladin_upload_object` takes `replace_existing`, and
  `paladin_complete_object` takes the `version_id` the upload answered.
- Migration 164 adds `object_versions.replaces_current`.
