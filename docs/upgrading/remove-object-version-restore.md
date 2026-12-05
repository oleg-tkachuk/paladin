## release/v0.7.0, sdk/python/v0.157.0, sdk/go/v0.157.0 — RestoreObjectVersion and Object.current_version are removed

`RestoreObjectVersion` moved the object's current-version pointer and
nothing else: a version keeps no bytes of its own, so the object went on
serving its latest content, size and ETag after a "restore". The RPC is
removed, and with it `Object.current_version` (field 25, now reserved), the
MCP tool `paladin_restore_version` and the console's Restore action on a
version. `ListObjectVersions` and `GetObjectVersion` are unchanged; a
version's `is_current` still marks the latest one.

A client calling `RestoreObjectVersion` now gets `unimplemented`; one reading
`current_version` reads nothing. To bring a trashed object back, use
`RestoreObject`. Versions that keep their bytes, with a restore that returns
them, are planned: BACKLOG.md, "Object versions keep their own bytes".
