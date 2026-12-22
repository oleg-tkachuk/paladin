## Unreleased — every soft delete records its delete marker

- In a versioned bucket, a soft delete by a batch operation or a lifecycle
  expiry now records the delete marker, as `DeleteObject` did, and a batch
  restore takes it off again; both on the transition's own transaction.
- A lifecycle expiry now announces `paladin.object.deleted` with
  `"mode": "soft"`, `"source": "lifecycle"` and the `rule` that expired it.
