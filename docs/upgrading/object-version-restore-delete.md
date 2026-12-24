## release/v0.9.0, sdk/python/v0.162.0, sdk/go/v0.162.0 — a version can be made current again or deleted

- `RestoreObjectVersion` makes a version with bytes (`has_bytes`) the
  object's current one again: a download with no `version_id` then serves
  its bytes. It takes the object's `resource_version` (stale is `ABORTED`),
  is authorized as a write of the object (`PutObject`, capability `put`),
  and no lock blocks it. It announces `paladin.object.version_restored`.
- `DeleteObjectVersion` deletes one version and, through the purge drainer,
  its bytes. It takes the object's `resource_version`, is authorized as a
  delete (`DeleteObject`, capability `delete`), and takes
  `bypass_governance_retention` as `DeleteObject` does: a `GOVERNANCE`
  retention yields to the bypass role, `COMPLIANCE` and a legal hold do not.
  Deleting the current version makes the newest remaining version with
  bytes current.
- Both answer `FAILED_PRECONDITION` for a delete marker (`RestoreObject`
  drops it), for an object in the trash (`RestoreObject` it first), and when
  the version that would become current has no bytes in the object's bucket,
  as after a storage migration. `DeleteObjectVersion` refuses the last
  version with bytes: delete the object with `DeleteObject`.
- `Object.current_version_id` names the version the object reads as.
- MCP tools `paladin_restore_version` and `paladin_delete_version`.
- Quotas still count only the current version's bytes.
