## release/v0.11.0, sdk/python/v0.171.0, sdk/go/v0.171.0 — `ExportAuditLog` answers with the entries

- **`AuditLogService/ExportAuditLog` returns `ExportAuditLogResponse`**
  (`generated_at`, `truncated`, `entries` of `AuditLogEntry`) instead of an
  `Operation`. The operation held raw JSON under a type no schema declares, so
  a client that speaks JSON, the console included, got an error for a
  successful export, and its name could not be looked up.
- **`ExportAuditLogRequest.destination` is gone.** Nothing was ever written to
  it. Save the entries where you need them.
- An export stops at 10,000 entries or 10 MiB and sets `truncated` when
  entries are left; narrow `filter` to read them. Entries now carry the
  capability and the states before and after the action, as in
  `ListAuditLog`.
- The console's Export button on the audit page saves a JSON file, and the
  MCP tool `paladin_audit_export` no longer takes `destination`.
