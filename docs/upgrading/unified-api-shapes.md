## release/v0.11.0, sdk/python/v0.172.0, sdk/go/v0.172.0 — RPC names, paging and types follow one shape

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
- **`PresignedUrl.expires_at` is a `Timestamp`** and replaces the string
  `expires_at_rfc3339`. In JSON it is still an RFC 3339 string, named
  `expiresAt`. The SDKs' `PresignExpiry` and `presign_expiry` read it.
- **An object lock's `mode` is the enum `ObjectLockMode`** in
  `SetObjectRetentionRequest` and `ObjectLockState`, as it is in a bucket's
  lock settings: JSON says `OBJECT_LOCK_MODE_GOVERNANCE` where it said
  `GOVERNANCE`. The enum moved from `paladin.admin.v1` to `paladin.common.v1`.
- **`PresignService.PresignDownload` is gone; call `ObjectService.DownloadObject`.**
  It takes the same fields and answers the same `download_url`, with the
  object beside it. The MCP tool `paladin_presign_download` keeps its name and
  still answers the URL alone.
- **`DownloadObject` charges the capability it is made with**, as
  `PresignDownload` did and the documentation said: with
  `capability.charge_per_request_amount` above zero, each download spends that
  amount of the token's budget, and one the budget does not cover is
  `RESOURCE_EXHAUSTED`. It used to be free, so check the budgets of tokens
  that download before upgrading.
