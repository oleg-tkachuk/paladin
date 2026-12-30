## release/v0.13.0 — multipart uploads and batch copies are announced

- An upload completed by `CompleteMultipartUpload`, of a new object or of a
  new version of one, and each object a batch copy creates now reach event
  subscribers as `paladin.object.uploaded`. They used to reach none, unless a
  storage event reported the bytes first. A subscription with an empty filter
  receives them too, so expect more deliveries after a large batch copy.
- A batch copy's event has `source` set to `copy` and names what was copied in
  `source_collection` and `source_object_id`, as `CopyObject`'s does. Its
  actor is whoever submitted the batch.
- Uploads and copies completed before the upgrade are not announced afterwards.
