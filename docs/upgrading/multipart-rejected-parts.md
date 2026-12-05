## release/v0.7.0 — a refused multipart part list is `failed_precondition`

`CompleteMultipartUpload` with a part list the object store refuses (an ETag
it never issued, parts out of order, a part below the minimum size, parts
that never landed) answered `internal`. It now answers `failed_precondition`:
list the parts that landed and complete with their ETags. Any other store
failure is still `internal`.
