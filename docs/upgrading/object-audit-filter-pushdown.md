## release/v0.7.0 — object and audit filters narrow in SQL like every other list

- **Object and audit list filters push down what every other list does**:
  negations, `!=`, `endsWith`, `size()` of a string, a set of values, and
  for objects `external_ref` and a `created_at` range. A filter made of those
  used to read the collection or the log a page at a time. No API change.
- **Audit facet counts follow the filter more closely.** They are counted
  over what the filter pushes down, which is now more of it, so a count can
  drop to what the pages then hold.
- **Migrations `147` and `148`** replace `search_object_ids` and
  `list_audit_entry_ids` with versions taking these predicates, and add
  `audit_hint_value` and `audit_entry_hints_hold`; nothing to do. Pods of the
  previous release fail object and audit lists between the migration and
  their replacement.
