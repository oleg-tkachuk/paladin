## release/v0.7.0 — restoring a version of a trashed object restores the object

`RestoreObjectVersion` on a soft-deleted object made the version current and
left the object `DELETED`. It now takes the object out of the trash first,
with `RestoreObject`'s own checks (its authorization, retention and a live
object under the same key), then makes the version current. A restore that
`RestoreObject` would refuse is refused the same way, and the version stays
where it was.
