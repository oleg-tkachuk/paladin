## release/v0.7.0 — audit filters on actor tenant and errors narrow in SQL

- **Audit list filters on `actor_tenant_id` and `is_error` push down**, to
  the list and to its facet counts alike. The outcome facet now counts only
  the outcome an `is_error` filter keeps. No API change.
- **Migration `150`** teaches `audit_hint_value` the two fields; nothing to
  do.
