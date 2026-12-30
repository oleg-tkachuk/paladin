## release/v0.13.0 — batch trash, restore and tag updates are announced

- Each object a batch moves to the trash, restores or retags now reaches event
  subscribers as `paladin.object.deleted` (with `mode` set to `soft`),
  `paladin.object.restored` or `paladin.object.updated`, as the single-object
  RPCs announce theirs. They used to reach none. A batch's permanent deletes
  were announced already. A subscription with an empty filter receives them
  too, so expect one delivery per object after a large batch.
- The actor is whoever submitted the batch.
- An object an earlier run of the batch already trashed or restored is not
  announced again; a tag update writes the tags again, and announces that.
