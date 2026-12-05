## release/v0.7.0 — batches select by filter, and run as the tenant they act on

- `ObjectSelector.filter` now selects. It was accepted and ignored, so a batch
  sent with a filter alone was refused as empty. The filter is expanded when
  the batch is accepted into the collection's matching objects in the state
  the batch acts on: live ones for a delete, copy or tag update, trashed ones
  for a restore. A selection larger than one batch takes is refused with
  `INVALID_ARGUMENT`; narrow the filter or split the batch.
- `names` and `filter` together are refused with `INVALID_ARGUMENT`, as is a
  selection of no objects (`selector selects no objects`, which replaces
  `object_ids must be non-empty`).
- A platform admin's batch on another tenant's collection is recorded as that
  tenant's operation. It used to fail as `INTERNAL`. The admin cannot yet read
  or cancel it by name (see BACKLOG).
