# API — Paladin

The RPC surface as the proto and the listeners define it. A change to the
contract changes this file in the same commit.

## Three planes, three ports, three audiences

Paladin is not one API. It is three Connect RPC surfaces, each on its own
listener, each accepting only tokens minted for it:

| plane | port | audience | package |
| --- | --- | --- | --- |
| data | 8080 | `paladin-data` | `paladin.data.v1` |
| iam | 8085 | `paladin-iam` | `paladin.iam.v1` |
| admin | 8090 | `paladin-admin` | `paladin.admin.v1` |

A binary run on the host with the config defaults serves data on 8083
(`#LocalDataPort` in `backend/internal/config/schema.cue`); the chart and the
compose config pin 8080.

The audience is enforced, not advisory: each plane's JWT verifier expects
that plane's audience, and the data and admin muxes are also wrapped with
`RequireAudience`, so a `paladin-data` token presented to the admin plane is
rejected before any handler runs. This is what stops a token handed to a
browser from reaching tenant administration.

- **Proto**: `proto/paladin/{admin,data,iam,common}/v1/`
- **Protocol**: Connect, Connect-Web and gRPC over the same endpoints
- **Handlers**: `backend/internal/api/{admin,data,iam}/v1/`, adapted to the
  generated Connect interfaces in `backend/internal/api/connectshim/`
- **Surface**: 160 RPCs across 28 services (inventory below)

## Two headers you cannot skip

These are where first integrations fail, so they come before the service list.

### `Idempotency-Key` where a repeat would do the work twice

These RPCs **require** an `Idempotency-Key` header. Missing it is
`InvalidArgument`, returned before the handler runs — not a warning, not a
default. `UploadObject` and `InitiateMultipartUpload` also take the key in the
request's `idempotency_key` field.

| Plane | RPCs |
| --- | --- |
| admin | every `Create*`, `APITokenService.CreateAPIToken`, `CapabilityService.IssueCapability`, `DelegateCapability` and `LeaseCapability`, `BackendService.RotateCredentials` |
| data | `CreateShareLink`, `UploadObject`, `InitiateMultipartUpload`, `CopyObject`, `BatchDeleteObjects`, `BatchCopyObjects`, `BatchRestoreObjects`, `BatchUpdateTags` |
| iam | `CreateUser` |

On any other write a key is optional and replayed the same way. The list is
`backend/internal/middleware/idempotency_required.go`; the SDKs and the
console send a key wherever the contract does not declare the RPC side-effect
free or idempotent, so they always satisfy it.

Derive the key from the identity of the thing being created, not from a fresh
UUID per attempt. A random key on every retry re-enters the handler and leans
on the create colliding; a stable key replays the first response, which is
what idempotent means.

```
Idempotency-Key: my-service-tenant-<tenant-id>
```

The replay is cached per (tenant, method, caller, key), together with a
fingerprint of the request. A key sent while its first call is still running
is `Unavailable` with a `Retry-After`: retry, and get that call's response. The same key with the same request replays; the same key with
a different request to that method is `InvalidArgument` — a key names one
request, not a session. Failures are not memoized — a call that errored can be
retried and succeed.

Three exceptions to the replay (`backend/internal/middleware/idempotency_skip.go`):
`AuthService` `Login`, `RefreshToken`, `ExchangeAudience` and `SwitchTenant`
are never memoized, whatever key is sent; nor are `DownloadObject`,
`PresignDownload` and `PresignPart`, which sign a new URL on every call and
charge for it; and a repeated key on an RPC whose
response carries a credential (`CapabilityService.IssueCapability`/`DelegateCapability`,
`APITokenService.CreateAPIToken`, `UserService.ResetPassword`) answers
`AlreadyExists` instead of replaying, because the credential was delivered
once and never stored.

### `resource_version` on updates and deletes

Mutations are optimistic-concurrency guarded. Read the resource, send back the
`resource_version` you read, and a concurrent write makes yours fail with
`Aborted` rather than silently winning. There is deliberately no bypass on
`UpdateTenant` or `UpdateBackend`; `DeleteBucket` and `DeleteCollection` offer
`skip_version_check` for operator tooling that has no prior read.

A `FieldMask` on the wire is a comma-separated string of camelCase names
(`"displayName,endpoint"`), not the `{paths: []}` object it is in code — the
canonical protojson form. Some sub-messages are mask-gated as whole groups:
naming `events` writes every field of it from your message, so send the group
you read back, or omit the path entirely.

## Authentication

A bearer token on every call except `AuthService.Login`, `RefreshToken` and
`ExchangeAudience`, which carry their credential in the request, and the HTTP
health probes ([health.md](../../docs/health.md)). `HealthService` is an
authenticated RPC like any other.

```
Authorization: Bearer <jwt>
```

An API token (`paladin_pat_…`) goes in the same header, or in
`X-Paladin-API-Token` behind a proxy that strips `Authorization`; a capability
token goes in `X-Paladin-Capability`, or in `Authorization` under the
`capability` scheme (`DPoP` for a key-bound one).

Claims that matter: `aud` (must match the plane), `tenant` (the tenant the
request acts on), `roles` (compared verbatim; platform roles use dot form —
`platform.admin`, not `platform-admin`).

Three ways to get one:

- **`AuthService.Login`** (iam plane) — subject + password, returns an access
  and a refresh token. `requested_audience` selects the plane; omitted means
  `paladin-data`. `X-Tenant-Id` is a hint for a subject registered in several
  tenants, and only a hint — the password still gates the request and the
  JWT's `tenant` claim is what every other RPC trusts.
- **API tokens** (`APITokenService`, admin plane) — long-lived machine
  credentials, the right choice for a service integrating with Paladin.
- **Capability tokens** (`CapabilityService`) — narrow, short-lived grants for
  a specific action on a specific resource.

Authorization is Cedar policy plus role checks, evaluated per RPC. A tenant
carries an inherited policy; buckets and collections can layer their own.

## Services

Every service and RPC in `proto/`, by plane.

**admin** (`:8090`, `paladin.admin.v1`)

| service | rpcs | methods |
| --- | --- | --- |
| `APITokenService` | 6 | `CreateAPIToken`, `RevokeAPIToken`, `ListAPITokens`, `GetAPIToken`, `GetSelfAPIToken`, `GetAPITokenUsage` |
| `AuditLogService` | 3 | `ListAuditLog`, `GetAuditLogEntry`, `ExportAuditLog` |
| `BackendService` | 10 | `CreateBackend`, `GetBackend`, `UpdateBackend`, `DeleteBackend`, `ListBackends`, `RotateCredentials`, `TestBackend`, `SetBackendEnabled`, `SetBackendReadOnly`, `SetBackendMaintenance` |
| `BillingService` | 4 | `GetTenantSummary`, `GetTenantTimeSeries`, `ListTenantSpend`, `GetBillingSettings` |
| `BucketService` | 16 | `CreateBucket`, `GetBucket`, `UpdateBucket`, `DeleteBucket`, `ListBuckets`, `SetBucketPolicy`, `SetLifecycleRules`, `SetObjectLock`, `SetVersioning`, `SetReplication`, `ListFailedReplicas`, `RedriveReplicas`, `GrantBucket`, `RevokeBucketGrant`, `ListBucketGrants`, `ListAccessibleBuckets` |
| `CELService` | 1 | `Validate` |
| `CapabilityService` | 9 | `IssueCapability`, `DelegateCapability`, `RevokeCapability`, `RevokeBiscuit`, `GetBiscuitUsage`, `GetCapability`, `ListCapabilities`, `GetCapabilityUsage`, `ListOperationGrants` |
| `CollectionService` | 7 | `CreateCollection`, `GetCollection`, `UpdateCollection`, `DeleteCollection`, `ListCollections`, `SetCollectionPolicy`, `BindCollectionToBucket` |
| `EventSubscriptionService` | 7 | `CreateSubscription`, `GetSubscription`, `UpdateSubscription`, `DeleteSubscription`, `ListSubscriptions`, `TestSubscription`, `RedriveFailedDeliveries` — deliveries are CloudEvents 1.0 envelopes ([event-delivery-dedup.md](../../docs/event-delivery-dedup.md)) |
| `MCPInspectService` | 3 | `Inspect`, `ListSessions`, `GetBridgeStatus` |
| `OAuthClientService` | 1 | `DeleteOAuthClient` |
| `PlatformOperationService` | 4 | `GetOperation`, `ListOperations`, `CancelOperation`, `DismissOperations` |
| `PolicyService` | 5 | `Validate`, `SimulateAuthz`, `GetEffectivePolicy`, `ListPolicyVersions`, `ReplayPolicy` |
| `QuotaService` | 3 | `GetQuota`, `SetQuota`, `ResetUsage` |
| `SystemService` | 5 | `GetConfig`, `GetDispatcherStats`, `GetPlatformStats`, `ListPlatformStatsTenants`, `GetPlatformHealth` |
| `TenantBudgetService` | 4 | `GetTenantBudget`, `SetTenantBudget`, `SummarizeTenantBudgets`, `ListReservations` |
| `TenantService` | 17 | `CreateTenant`, `GetTenant`, `UpdateTenant`, `DeleteTenant`, `ListTenants`, `SetInheritedPolicy`, `RestoreTenant`, `PurgeTenant`, `PreviewPurgeTenant`, `MigrateTenantStorageLayout`, `GetTenantStorageMigration`, `CancelTenantStorageMigration`, `GetTenantDefaultBinding`, `SetTenantDefaultBinding`, `ListRetiredTenantSlugs`, `ReleaseTenantSlug`, `ClearTenantDefaultBinding` |

**data** (`:8080`, `paladin.data.v1`)

| service | rpcs | methods |
| --- | --- | --- |
| `BatchService` | 4 | `BatchDeleteObjects`, `BatchCopyObjects`, `BatchRestoreObjects`, `BatchUpdateTags` |
| `MultipartUploadService` | 5 | `InitiateMultipartUpload`, `PresignPart`, `CompleteMultipartUpload`, `AbortMultipartUpload`, `ListParts` |
| `ObjectService` | 17 | `UploadObject`, `DownloadObject`, `GetObject`, `LookupObject`, `UpdateObject`, `CompleteObject`, `DeleteObject`, `RestoreObject`, `CopyObject`, `ListObjects`, `CountObjects`, `ListObjectVersions`, `GetObjectVersion`, `SetObjectRetention`, `SetObjectLegalHold`, `GetObjectLock`, `SetObjectTaint` |
| `ObjectTagService` | 4 | `GetObjectTags`, `PutObjectTags`, `DeleteObjectTags`, `ListDistinctTags` |
| `OperationService` | 4 | `GetOperation`, `ListOperations`, `CancelOperation`, `DismissOperations` |
| `PresignService` | 2 | `RegenerateUploadUrl`, `PresignDownload` |
| `ShareLinkService` | 4 | `CreateShareLink`, `GetShareLink`, `ListShareLinks`, `RevokeShareLink` |
| `StorageBootstrapService` | 1 | `EnsureTenantStorage` |

**iam** (`:8085`, `paladin.iam.v1`)

| service | rpcs | methods |
| --- | --- | --- |
| `AuthService` | 8 | `Login`, `RefreshToken`, `Revoke`, `WhoAmI`, `ChangePassword`, `ExchangeAudience`, `ListMyMemberships`, `SwitchTenant` |
| `HealthService` | 2 | `GetVersion`, `GetHealth` |
| `UserService` | 10 | `CreateUser`, `GetUser`, `UpdateUser`, `DeleteUser`, `ListUsers`, `GrantScopes`, `RevokeScopes`, `ResetPassword`, `ListOAuthGrants`, `RevokeOAuthGrant` |
| `UserSettingsService` | 5 | `GetMine`, `UpdateMine`, `GetForUser`, `ListByTenant`, `DeleteForUser` |

Paladin never proxies object bytes. Uploads and downloads are presigned URLs
the client uses directly against the storage backend; the data plane issues
them and records the result.

### An upload to an existing key makes a version

With versioning on, `ListObjectVersions` and `GetObjectVersion` report each
upload and delete marker of an object. An `UploadObject` to a key that
exists makes a new version with bytes of its own under a key of its own: the
response carries its `version_id`, which `CompleteObject` takes back, and
the promote makes it current (ADR-0054). A multipart upload to an existing
key makes a version the same way; its `upload_id` names the version, and
`CompleteMultipartUpload` makes it current. An upload to an existing key
in a bucket with versioning off is refused `already_exists`, unless it sets
`replace_existing`: then it makes a version the same way, and its
completion deletes the bytes the object read as, authorized as a write and
a delete of the object and refused `failed_precondition` while they are
under retention or a legal hold. An object in the trash, or with an upload
in flight, still answers `already_exists`.
`DownloadObject` and `PresignDownload` take a `version_id` to read an older
version's bytes, authorized as a read of the object; a version whose
`has_bytes` is false, such as a delete marker, answers `not_found`.
`RestoreObjectVersion` makes a version with bytes current again, authorized
as a write of the object; `DeleteObjectVersion` deletes one version and its
bytes, authorized as a delete and refused by the version's lock as
`DeleteObject` is. Both take the object's `resource_version`, and
`Object.current_version_id` names the version the object reads as.
A tenant's and a bucket's stored bytes count every version with bytes; the
object counts count objects, so a new version of a live key takes no slot
under `max_object_count`. A storage migration moves every version with its
object. A lifecycle rule's `noncurrent_expiration` deletes the versions that
stopped being current at least `after` ago, keeping the `keep_newest` most
recent, and leaves a locked version alone. The design is
[ADR-0054](../../docs/adr/0054-every-object-version-owns-its-bytes.md).

### Share links are redeemed on their own host

`ShareLinkService` is served only with `features.share_links` on
([ADR-0053](../../docs/adr/0053-a-share-link-is-a-capability-behind-a-secret-url.md)). `CreateShareLink` pins the
object's current version and returns the link's URL once, on
`share.public_url`; the server keeps only a hash of its secret.
`GetShareLink` and `ListShareLinks` never return it. A link is named
`tenants/{tenant}/shareLinks/{id}` and is `ACTIVE`, `EXPIRED`, `EXHAUSTED`,
`REVOKED` or `ORPHANED` (its version was deleted, its object went to the
trash or was tainted). A link serves the version it was made on: after a
newer version becomes current it keeps serving that one, and
`ShareLink.version_current` turns false. A capability caller needs the `share` op to create or revoke one, and
a link can do no more than the caller could: its TTL and source networks are
cut to the caller's.

The URL is redeemed on the share host, which serves `/s/` alone and no RPC:
a `GET` answers a small download page, its `POST` counts a download and
answers `302` to a presigned GET, and the cookie it sets lets that browser
resume for `limits.share.session_window` without a second count. A wrong,
unknown or malformed link is the same `404`.

## Resource names

AIP-style, and they are the identifiers — not a display convenience:

```
tenants/{tenant_id}
storageBackends/{backend_id}
storageBackends/{backend_id}/buckets/{bucket_id}
tenants/{tenant_id}/collections/{collection}
operations/{operation_id}
tenants/{tenant_id}/operations/{operation_id}
```

`tenants/{tenant_id}` on `TenantService` accepts a UUID or a slug. Under a
tenant (`tenants/{tenant_id}/collections/…`, `…/objects/{object}`) the
`{tenant_id}` is the UUID. Collection names on `CollectionService` also accept
the canonical and bare shapes; see
[canonical-resource-names.md](canonical-resource-names.md).

An operation is named `operations/{operation_id}` in the caller's own tenant.
A batch a platform admin runs on another tenant's collection is that tenant's
operation, and its name carries the tenant:
`tenants/{tenant_id}/operations/{operation_id}`. The batch RPCs return that
form, so do `ListOperations` and `GetOperation` for another tenant's
operations, and `GetOperation`, `CancelOperation` and `DismissOperations` on
both planes accept it — from a platform admin for another tenant, from anyone
for their own. Treat an operation name as opaque: read it back as it was
given, never rebuild it from the id.

## List filters

The `filter` field on list RPCs is a CEL expression evaluated against each
row. Part of it is also
pushed into the SQL query so the filter selects from the table, not from
whichever page the cursor landed on. The pushed part only narrows the
candidate set: the full CEL program still runs over every fetched row, so a
predicate that is not pushed costs a wider scan, never a wrong answer. A page
whose rows all fail the filter can come back empty with a `next_page_token`;
keep paging.

`ListTenants`, `ListBuckets`, `ListBackends`, `ListCollections`, `ListUsers`
and `ListOperations` share one walker (`backend/internal/filter/cel/pushdown.go`).
It reads the top-level `&&` chain and pushes:

- string equality, either operand order, and `field in ["a", "b"]` — a
  value set, sent as `col = ANY($n::text[])`; an empty list is not pushed;
- a `||` of such equalities or `in` lists on the **same** field, as the union
  of their values;
- `field != "x"`, over `coalesce(col, '')`;
- booleans: `field == true`, `!field`, a bare `field`;
- `field.startsWith("x")` and `field.contains("x")`;
- `created_at >= timestamp(…)` / `<=`; strict `>` and `<` are widened to the
  inclusive bound, and the CEL pass drops the boundary row.

Not pushed, evaluated only in memory: a `||` across fields or over anything
but equalities, `labels[…]`, other functions, and `updated_at`. A filter that
does not parse pushes nothing. Objects and the audit log have their own
walkers (`objectpushdown.go`, `auditpushdown.go`) under the same contract.

## Errors

Connect codes, mapped centrally (ADR-0002) so the same condition answers the
same way everywhere. The ones worth branching on:

| code | means |
| --- | --- |
| `already_exists` | the resource is there; a create can stop retrying |
| `failed_precondition` | something else is unmet — a referenced row is missing, or the resource is held by another |
| `aborted` | `resource_version` was stale; re-read and retry |
| `resource_exhausted` | a quota or capability budget rejected it |
| `unauthenticated` | no token, wrong audience, or bad credentials |

`already_exists` and `failed_precondition` are deliberately distinct: a caller
retrying a create needs to tell "it exists" from "something else is wrong".

Within a code, the reason says which condition it was: an error mapped from a
domain condition carries a `google.rpc.ErrorInfo` with `domain` `paladin` and
`reason` set to a `paladin.common.v1.ErrorReason` value name
(`proto/paladin/common/v1/error_reason.proto`) — `VERSION_CONFLICT`,
`COLLECTION_NOT_EMPTY`, `BUCKET_NOT_FOUND`, the `CAPABILITY_*` refusals.
Branch on the reason, never on the message; a reason a client does not know
counts as the code alone. Some reasons carry `ErrorInfo.metadata`:
`ERROR_REASON_COLLECTION_NOT_EMPTY` (`failed_precondition`, from
`DeleteCollection`) says what holds the collection, as base-10 integers under
`live_objects` and `trashed_objects` — a trashed object holds it as much as a
live one.

## Pagination

List RPCs take a `paladin.common.v1.PageRequest`: `page_size` from 0 to 1000,
0 meaning the server default, and each RPC caps it at its own maximum;
`page_token` is the opaque `next_page_token` of the previous response. An
empty `next_page_token` is the last page. `total_size` is set only where an
RPC documents it.

## Validation

Every message is validated against `buf.validate` annotations by an
interceptor, before the handler. Violations are `InvalidArgument` with the
offending field named.

## Compatibility

The wire contract is pinned to a published baseline tag (`API_BASELINE_TAG` in
`backend/scripts/proto-breaking.sh`, `api/v0.20.0` at time of writing) and
`buf breaking` runs against it in `verify-all`. Pre-1.0
the project still breaks compatibility deliberately — see
[docs/upgrading.md](../../docs/upgrading.md), which records every such change
and the procedure for making one. What is not possible is breaking it by
accident.

If you pin anything, pin a tag. `api/latest` moves.
