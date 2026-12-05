## release/v0.7.0 — the dispatcher takes tenants in turns; an empty filter skips charges and audit events

- A subscription with no filter no longer receives `paladin.capability.charged`,
  `paladin.capability.refunded` or `paladin.audit.*`. A subscriber that relied
  on an empty filter for them sets one that names them, such as
  `kind == "capability"` or `kind == "audit"`; every other event still reaches
  an empty filter.
- The dispatcher fans out recorded events and claims due deliveries in turns
  across tenants, so one tenant's burst no longer delays every other tenant's
  events. Within a tenant, order is unchanged.
- Migrations 145 and 146 add the tenant-leading indexes the turns read
  (`CREATE INDEX CONCURRENTLY`).
