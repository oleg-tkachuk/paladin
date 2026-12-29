## Unreleased — RPC names, paging and types follow one shape

Clients and server must move together: the old names, fields and values are
gone, and an older client gets `UNIMPLEMENTED`, or a validation error, for the
calls below.

- **Methods name their resource**, as `GetBucket` and `ListBuckets` do, and
  their messages are `<Method>Request` and `<Method>Response`.

  | Service | Was | Is |
  |---|---|---|
  | `CapabilityService` | `Issue` | `IssueCapability` |
  | | `Delegate` | `DelegateCapability` |
  | | `Revoke` | `RevokeCapability` |
  | | `Get` | `GetCapability` |
  | | `List` | `ListCapabilities` |
  | | `GetUsage` | `GetCapabilityUsage` |
  | | `Lease` | `LeaseCapability` |
  | | `GetDefaults` | `GetCapabilityDefaults` |
  | `APITokenService` | `Create` | `CreateAPIToken` |
  | | `Revoke` | `RevokeAPIToken` |
  | | `List` | `ListAPITokens` |
  | | `Get` | `GetAPIToken` |
  | | `GetSelf` | `GetSelfAPIToken` |
  | | `GetUsage` | `GetAPITokenUsage` |
  | `TenantBudgetService` | `Get` | `GetTenantBudget` |
  | | `Set` | `SetTenantBudget` |
  | | `Summarize` | `SummarizeTenantBudgets` |

  The other methods of these services keep their names; their messages lose
  the service's prefix (`CapabilityServiceRevokeRunRequest` is
  `RevokeRunRequest`). Cedar actions and capability operations do not change.
- **The audit log records the new names.** An action is the RPC's path, so new
  entries say `/paladin.admin.v1.CapabilityService/IssueCapability` where older
  ones say `…/Issue`. A saved filter, an event rule or an alert that names one
  of the methods above needs both.
- **Every list pages with `page`** (`PageRequest`) and answers `page`
  (`PageResponse`). `ListCapabilities`, `ListAPITokens`, `ListReservations`,
  `SummarizeTenantBudgets` and `ListUserCapabilities` had `page_size`,
  `page_token` and `next_page_token` of their own; those fields are gone, as
  is `SummarizeTenantBudgets`' `limit`, now `page.page_size`. A `page_size`
  above 1000 is refused, as in the other lists.
