# Upgrading

## Changing the API contract

`buf breaking` runs in `verify-all`, and so in CI, against the tag
pinned as `API_BASELINE_TAG` in `backend/scripts/proto-breaking.sh`, and
**blocks**. The contract is pre-1.0 (`api/v0.x`) and still breaks
compatibility deliberately, so the gate does not forbid it. It forbids doing
it by accident.

To land a deliberate breaking change:

1. Make the change and let CI fail on it. Read the failure: `buf` names the
   message, the field number and what changed.
2. Decide it is worth it. The common case is a field rename that keeps the
   number — gRPC clients survive that, JSON clients do not, and nothing at
   runtime will tell you which you broke.
3. Note it in a file of its own, `docs/upgrading/<slug>.md`, headed
   `## Unreleased — <title>`, in the commit that makes the change; do not
   edit this guide. The release renames the heading to the tags that shipped
   it, reading which streams it belongs to from the commit that added the
   file ([`.github/ci/upgrade-sections.ts`](../.github/ci/upgrade-sections.ts)),
   and writes every file into this guide below, newest first: a section
   written in a commit of documentation alone reads as the product's and
   stays Unreleased through every SDK release. Until a release has run, a
   change's note is in `docs/upgrading/` alone. A note written straight into
   this guide conflicted with every release that named a section beside it.
4. Cut the next baseline once the change is merged:

   ```
   git tag -a api/v0.15.0 -m "…what changed and why"   # the NEXT number
   git tag -f api/latest
   git push origin api/v0.15.0 && git push --force origin api/latest
   ```

   Then bump `API_BASELINE_TAG` in `backend/scripts/proto-breaking.sh` to it.

   The baseline releases nothing. The SDKs release themselves, as
   `sdk/go/vX.Y.Z`, from the commits that touch `sdk/` or `proto/` — see
   [releasing.md](releasing.md).

   A new number rather than `-f` on the current one: the tags are the record
   of what the contract WAS at each point, and force-moving a published tag
   redefines it under anyone who pinned it. `api/latest` is the only one that
   moves, which is what its name promises. The tag history — v0.1.0 through
   v0.14.0 — is what this procedure has actually been doing; the instruction to
   force-move said otherwise and was wrong.

The baseline is a tag rather than the default branch on purpose: a branch
moves with every merge, so comparing against `main` from `main` compares the
tree with itself and passes without checking anything.

### A field keeps its meaning

`buf breaking` sees a field renamed or renumbered, never one whose meaning
changed under the same name. That is the change a client cannot catch: it
compiles, it runs, and it reads the wrong thing. So:

- A field that can be empty for more than one reason ships with a status
  beside it from its first release, naming why it is empty. The Biscuit on an
  Issue answer went empty for a capability without `share` with nothing
  saying so, and `biscuit_status` came two releases later.
- A field never changes what it means. Add a field, or a status value, and
  deprecate the old one; its section here says what to read instead.
- A value a client spells — an operation, a plane — is a type in both SDKs
  (`paladin.Op`, `paladin.Plane`), so a misspelling fails where it is written.

### Server and SDK

The Go and the Python SDK version apart (`sdk/go/vX.Y.Z`, `sdk/python/vX.Y.Z`)
and the server on its own (`vX.Y.Z`): a number in one says nothing of the
others. A section is headed by the tags of every release that carries its
change, and one whose change the server makes says, in a **Server:** line,
which server release a client sees it from.

Most server releases work with any SDK of the same contract. These need at
least the SDK named, and their sections say why:

| Server | Needs at least | Why |
| --- | --- | --- |
| `v39.0.0` | `sdk/go/v0.93.0` | the data plane's operations are namespaced; a caveat naming bare `presign` or `tag` is refused |
| `v27.5.0`, with `capability.dpop_nonce` on | `sdk/go/v0.62.0` | an older SDK cannot answer a DPoP nonce challenge |

A section that needs a newer SDK says so in its first lines, and adds its row
here.




<!-- sections: written by the release from docs/upgrading/, newest first; add a file there instead -->

## release/v0.14.1 — config and grants roll back with the release

- The serving pods mount `<fullname>-serving-config`, an ordinary ConfigMap: a
  failed migration no longer leaves the new config beside the old pods, and
  `helm rollback` restores it. `<fullname>-config` stays, as the migrate and
  bootstrap Jobs' hook copy; read the new one for what a pod runs on.
- The serving roles' Secret grants are ordinary Roles named
  `<fullname>-<role>-secret-reader`. The hook objects they replace,
  `<fullname>-secret-reader-<role>`, are tracked by neither Helm nor ArgoCD,
  so delete them once the new pods are up (`clusterrole,clusterrolebinding`
  with `rbac.secretReader.clusterWide`):

  ```bash
  for role in admin api dispatcher iam ingest mcp session worker; do
    kubectl -n paladin delete role,rolebinding \
      "paladin-core-secret-reader-$role" --ignore-not-found
  done
  ```

  Keep the ones ending in `-migrate` and `-bootstrap`: the Jobs use them.
- `terminationGracePeriodSeconds` defaults to 45. Shutdown takes up to 32s, and
  at 30 the kubelet cut the last requests off. If you raise
  `config.runtime.shutdown_timeout`, raise this with it.
- `traefik.backendTLS.enabled` has no default: unset, it follows
  `internalTLS.enabled` and `config.api.server.data.tls.enabled`. A value you
  set still wins.
- `config.worker.ops_url` and `config.dispatcher.ops_url` follow the release's
  name instead of assuming `paladin-core`.
- The `mcp` role's readiness probe asks `/readyz`, not liveness.
- `values-prod.yaml` and `values-staging.yaml` of both charts request what the
  roles use, and prod spreads each role over zones on its own. The spread uses
  `matchLabelKeys`, which Kubernetes before 1.27 ignores.

## release/v0.14.1 — the shipped overlays grant less

- The shipped overlays leave `rbac.secretReader.secretNames` empty. A name
  there is granted to every role, and the lists they carried let all of them
  read the `paladin_migrate` password. The chart derives each role's Secrets
  from its config. If your values copied the list, drop it; keep only a name no
  config field carries.
- New `traefik.planes.admin.onSharedHosts`, `true` by default. `false` drops
  the admin rule from `traefik.hosts`, so the plane is reachable only inside
  the cluster, where the console's session role dials it. The prod, staging and
  dev overlays set it.
- New `postgres.reaper.{user,existingSecret,key,namespace}`: the connection of
  the worker's and the dispatcher's cross-tenant jobs. Empty, as before, runs
  them as `paladin_migrate`, which owns the schema. The prod and staging
  overlays name `paladin-postgresql-reaper-user`: give `paladin_reaper` a LOGIN
  and that Secret before you install from them.

## release/v0.14.1 — the shipped overlays come up

- `internalTLS.roles` defaults to `[api, iam, admin, mcp, session]`. The
  `session` role dials the planes with the same certificate, and without the
  mount it exits at boot. If you set the list yourself, add `session`.
- The migrate and bootstrap Jobs mount `postgresCa.secretName`, as the role
  pods do, so a DSN with `sslmode=verify-full` works for them too.
- `podDisruptionBudget` defaults to `maxUnavailable: 1` in both charts instead
  of `minAvailable: 1`. A `minAvailable` you set still wins; at or above a
  role's replica count it blocks every node drain. `values-prod.yaml` had that
  with `minAvailable: 2`, and no longer sets it.
- The console mounts only the `caSecret.key` entry of `backend.caSecret`, not
  the private key beside it.

## release/v0.14.0 — a lifecycle expiration leaves locked objects

- A bucket's `expiration` rule no longer moves an object to the trash while
  its current version is under an active retention or a legal hold. The
  object expires on the first tick after the lock ends. The worker logs how
  many objects of a collection it left (`locked_objects`).
- Objects an earlier release expired under a lock stay in the trash, where
  the lock keeps their bytes; `RestoreObject` brings one back.

## release/v0.14.0, sdk/python/v0.176.0, sdk/go/v0.176.0 — capabilities are listed by the start of their subject

- `ListCapabilitiesRequest` takes `subject_prefix`: the capabilities issued to
  a subject that starts with it. Naming both it and `subject` is
  `InvalidArgument`.

## release/v0.14.0, sdk/python/v0.176.0, sdk/go/v0.176.0 — the platform statistics name the tenants behind two more counts

- `ListPlatformStatsTenants` takes two more signals:
  `PLATFORM_STATS_SIGNAL_API_TOKENS_NEVER_USED` and
  `PLATFORM_STATS_SIGNAL_SUBSCRIPTIONS_DISABLED`. The worker answers them, so
  it is upgraded no later than the admin role.

## release/v0.14.0, sdk/python/v0.176.0, sdk/go/v0.176.0 — `CreateBackend` refuses an id that is not a name segment

- `CreateBackendRequest.backend_id` is 3 to 63 lowercase letters, digits and
  hyphens, starting and ending with a letter or digit. Anything else is
  `InvalidArgument`: an id with a `/` in it registered a backend no resource
  name could address. A script that registers backends under other ids, such as
  one with an underscore, renames them first. Backends already registered, and
  those `storage.backends` lists, are not affected.
- `backend.backend_id` in the same request is empty or equal to `backend_id`.
  A different one is `InvalidArgument`; it used to win.

## release/v0.14.0, sdk/python/v0.176.0, sdk/go/v0.176.0 — a storage migration says when it completed

- `StorageMigrationStatus` answers `completed_at`, when the last object had
  moved. It is unset before that, and again once the migration rolls back.

## release/v0.14.0, sdk/python/v0.176.0, sdk/go/v0.176.0 — connected applications are named, and capabilities say what limits them

- `OAuthGrant` and `UserCapability` answer `client_name`, what the client calls
  itself. A client that registered itself chose the name, so show `client_id`
  beside it.
- `UserCapability` answers the resources a capability is narrowed to, and its
  `request_ceiling` and `budget_ceiling`. A server older than this leaves both
  ceilings unset, which says nothing of what limits the capability.

## release/v0.14.0 — a bucket without a quota is answered, not `NotFound`

- `GetQuota` for a bucket that never had a quota set answers a quota with no
  caps, no `usage` and `resource_version` `"0"`, as it does for a tenant.
  `NotFound` now means the bucket itself is not there. A client that read
  `NotFound` as "no quota" checks for version `"0"` instead.

## release/v0.13.0 — a tenant without a quota is answered, not `NotFound`

- `GetQuota` for a tenant that never had a quota set answers a quota with no
  caps, no `usage` and `resource_version` `"0"`, the version `SetQuota` takes
  to create it. `NotFound` now means the tenant itself is not there. A client
  that read `NotFound` as "no quota" checks for version `"0"` instead.
- A bucket without a quota is still `NotFound`.

## release/v0.13.0 — a user's timezone is empty until they choose one

- `UserSettings.timezone` is empty for a user who has not chosen a timezone,
  where it was `UTC`; the console then shows times in the browser's.
  `UpdateMine` takes an empty timezone, which returns the user to that.
- Migration `171` empties every stored `UTC`, which was also written for users
  who had only saved something else and cannot be told from a choice. A user
  who wants `UTC` chooses it again on the profile page.

## release/v0.13.0 — the console's dashboard says what it could not check

- **"All clear" takes every check to have answered.** One that could not be
  read is named, with its reason and a retry; health is every role's, not the
  IAM role's. The page asks again every 30 seconds, and its Live switch
  pauses it.
- **Health Status, Operations and Audit Logs** moved to a Monitoring group at
  the top of the sidebar.
- **The operations page keeps its scope and failures filter in the address**,
  and lists every tenant's for a platform admin. That needs the admin role on
  the same release: an older one refuses `all_tenants` as an unknown field, and
  the dashboard says it could not check the operations.

## release/v0.13.0, sdk/python/v0.175.0, sdk/go/v0.175.0 — a platform admin lists every tenant's operations

- **`paladin.admin.v1.ListOperationsRequest` gains `all_tenants`**: every
  tenant's operations in one order, for a platform admin alone; refused beside
  `tenant_id`. Additive: an empty `tenant_id` still lists the caller's own
  tenant.
- **Migration `170`** lets a cross-tenant read see `operations` through
  row-level security; nothing to do.

## release/v0.13.0 — event sinks reach public addresses and assigned Secrets only

- **HTTP, NATS, RabbitMQ and Kafka sinks no longer reach internal addresses**:
  private, loopback, link-local, shared and reserved ranges are refused when
  the connection is made, whatever name led there. If any of your subscriptions
  delivers inside the cluster or to a private network, list those networks
  before the upgrade, on both the admin plane and the dispatcher:

  ```yaml
  dispatcher:
    sinks:
      allowed_networks: ["10.96.0.0/12"]
  ```

  A Service is dialed at its ClusterIP and a headless one at its pods'
  addresses, so list the ranges your sinks need, as narrow as they allow. A
  Kafka or NATS cluster must be listed for every address it advertises. An
  egress proxy named by `HTTPS_PROXY` counts as a destination. SQS is not
  affected.
- **A `k8s:` reference reads only a Secret assigned to the subscription's
  tenant.** Annotate each Secret your sinks use with the ids of its tenants:

  ```bash
  kubectl -n <runtime_secrets.namespace> annotate secret <name> \
    paladin.io/sink-tenants=<tenant id>[,<tenant id>]
  ```

  Without the annotation its deliveries fail and are retried. Deliveries that
  ran out of attempts are queued again by `RedriveFailedDeliveries`.

## release/v0.13.0 — more published credentials stop a deployment from starting

- Outside the disposable environments, the server also refuses to start when a
  Postgres DSN, `ingest.rabbitmq.url`, `ingest.nats.token`,
  `capability.dpop_nonce.key`, an OAuth seed client or the MCP exchange client
  carries a password this repository publishes, or a placeholder. Set a real
  secret in each field the error names.

## release/v0.13.0 — the OAuth sign-in page is rate limited

- Signing in at `/oauth/authorize` counts against the same limits as
  `AuthService.Login`, per subject and per address, and a failed attempt is
  audited as `iam.OAuthLoginFailed`.
- `/oauth/token` limits count per client and address rather than per client.
- `/oauth/register` is limited per address by the new
  `auth.oauth.register_rate_limit_per_minute`, 10 when unset.
- The console server passes the browser's address on, so
  the IAM listener's `trusted_proxies` and `real_ip_header` must cover it;
  otherwise everyone behind the console counts as one address.

## release/v0.13.0, sdk/python/v0.174.0, sdk/go/v0.174.0 — switching tenant takes the password of the user there

- **`AuthService.SwitchTenant` requires `password`**, the password of the
  caller's user in the target tenant. A request without it is refused with
  `InvalidArgument`, and a missing user and a wrong password with the same
  `PermissionDenied`. A federated user, who has no password, signs in to the
  other tenant instead. The console asks for it; regenerate or update SDKs to
  send it.
- `SwitchTenant` counts against the login rate limit of the target tenant.
- `ListMyMemberships` fills `roles` and `disabled` for the caller's current
  tenant only.
- `Login` answers a disabled or federated user, and one that does not exist,
  as a wrong password unless the password was right.

## release/v0.13.0 — a tenant admin grants only the roles of its own tenant

- **`UserService` refuses a grant above the caller's own authority**, with
  `PermissionDenied`. A `platform.admin` still grants anything. Anyone else
  grants the roles they hold, `tenant.user` and `mcp.operator`; a
  `tenant.admin` also grants `collection:admin` and `policy.author`. Every
  other role takes a `platform.admin`, one only your own policies know
  included.
- The same bound holds for managing a user who already holds more: updating,
  deleting, changing scopes and resetting the password.
- Only a `platform.admin` grants the `*` scope, and a caller confined to
  scopes cannot create or manage a user with wider ones. A user with no scopes
  counts as unconfined.
- `ResetPassword` ends every session of the user. It fails with `Internal` if
  the sessions could not be ended: repeat it.
- Before the upgrade, review who holds `platform.*` and `iam.admin` and
  unscoped users you did not create: existing grants are kept.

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

## release/v0.13.0 — multipart uploads and batch copies are announced

- An upload completed by `CompleteMultipartUpload`, of a new object or of a
  new version of one, and each object a batch copy creates now reach event
  subscribers as `paladin.object.uploaded`. They used to reach none, unless a
  storage event reported the bytes first. A subscription with an empty filter
  receives them too, so expect more deliveries after a large batch copy.
- A batch copy's event has `source` set to `copy` and names what was copied in
  `source_collection` and `source_object_id`, as `CopyObject`'s does. Its
  actor is whoever submitted the batch.
- Uploads and copies completed before the upgrade are not announced afterwards.

## release/v0.12.0, sdk/python/v0.173.0, sdk/go/v0.173.0 — the Python SDK requires Python 3.14

- **Breaking, Python SDK.** `requires-python` is `>=3.14`; 3.13 is no longer
  installable or tested. A worker on 3.13 stays on the last SDK release that
  supported it, or moves to 3.14 or 3.15.

## release/v0.12.0 — deleting a bucket's registration waits for its older versions' bytes

- `DeleteBucket` without `delete_on_backend` dropped the purge debts for the
  bytes of deleted objects' older versions, so those bytes stayed in the
  backend's bucket for good. It is now refused `FAILED_PRECONDITION` with the
  reason `BUCKET_IN_USE` until the purge drainer has deleted them, as it
  already was for an object's own bytes. Call it again after the drainer has
  run: such a debt is due once the reconciler's write-settle grace has passed.
- A delete with `delete_on_backend` is accepted as before, and so is a delete
  of the registration of a bucket in `deletion_failed`.
- An older version's bytes are now deleted without waiting for its upload URL to
  expire; what the URL writes later is deleted after it expires.
- Bytes left behind by earlier deletes are not found or removed.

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

## release/v0.11.0, sdk/python/v0.171.0, sdk/go/v0.171.0 — one call at a time per `Idempotency-Key`

- **Two overlapping calls with one `Idempotency-Key` no longer both run.** The
  one that arrives while the first is still running is answered `Unavailable`
  with `Retry-After: 1` and the new reason
  `ERROR_REASON_IDEMPOTENCY_KEY_IN_USE`. Retry with the same key: the answer
  is the first call's response. Both SDKs retry `Unavailable` by themselves
  when retries are on.
- **A response is replayed only to the caller it was given to.** The key alone
  let another user of the same tenant read it, past the policy check of the
  call. A service that retries under a different credential kind or subject
  runs the call again.
- **`DownloadObject`, `PresignDownload` and `PresignPart` ignore the key.**
  Each call signs a new URL, and is charged to the capability; the signed URLs
  are no longer stored for a day.
- Responses stored before the upgrade are not replayed after it: a retry that
  spans the upgrade runs the call again.
- Migration `168` adds the table `idempotency_reservations` and the nullable
  column `idempotency_keys.principal`.

## release/v0.11.0 — a `resource_version` of `0` is refused

- **Every RPC that changes or deletes an existing resource answers
  `InvalidArgument` to a `resource_version` below 1.** `"0"` passed the
  schema, which asks only for a non-empty value, and the store read a zero as
  "do not check", so the write overwrote a concurrent change and answered
  success.
- Pass the version the last read returned. A client that sent `"0"` to skip
  the check now has to read the resource first.
- `DeleteBucket` and `DeleteCollection` still delete without the check when
  `skip_version_check` is set.
- `SetQuota` and `TenantBudgetService/Set` are unchanged: there `"0"` asserts
  that no quota or budget exists yet, and is a conflict if one does.

## release/v0.11.0 — a bucket deleted soon after its objects no longer gets stuck

- `DeleteBucket` with `delete_on_backend` is accepted while the bucket still
  owes keys that hold no delete of it: what a deleted object's upload URL could
  write, and the bytes of its older versions. A store that refuses to delete a
  bucket with contents, as S3 does, answered `BucketNotEmpty`; the purge drainer
  pays nothing in a bucket being deleted, so the bucket stayed in
  `deletion_failed`. The bucket reconciler now deletes those keys before it
  deletes the bucket, without waiting for the upload URLs to expire.
- A bucket already stuck this way goes once `DeleteBucket` is called on it
  again, which starts its attempts over.

## release/v0.11.0 — a tenant is told when a quota is running out

- A new worker job, `quota_alerts`, emits `paladin.quota.threshold_reached`
  when a tenant's or a bucket's usage reaches 80, 90 or 100 % of a cap. It is
  on by default. Event subscriptions with an empty filter receive the event;
  one that should not can filter on `type`.
- The first run after the upgrade announces every quota already past a
  threshold, once.
- `worker.jobs.quota_alerts.thresholds` changes the percents, and
  `worker.jobs.quota_alerts.interval: 0` turns the job off. Migration 167 adds
  its table, `quota_alerts`.

## release/v0.10.0, sdk/python/v0.170.0, sdk/go/v0.170.0 — every text, list and map of a request has a largest size

- Every string, list and map a caller fills in a request declares its largest
  size in the contract. A larger one is refused as `INVALID_ARGUMENT` before
  any handler runs, with protovalidate's message and the
  `buf.validate.Violations` detail naming the field and the rule. Until now
  most were held only by the 4 MiB a whole request may take.
- The limits, in characters unless said otherwise:

  | Field | Limit |
  |---|---|
  | Resource names and parents | 1024; `resource_name` of the policy RPCs 2048 |
  | Ids and `resource_version` | 255 |
  | Object keys | 1024 bytes; a new key keeps its own limit of 731 |
  | Display names, content types, roles, scopes, audiences, regions and other short text | 255 |
  | Subjects, reasons, passwords, checksums, ETags, `external_ref`, `idempotency_key`, `cache_control`, `content_disposition` | 1024 |
  | URLs, endpoints, secret references, OAuth client ids, a capability's resource prefixes and URIs | 2048 |
  | Page tokens, Kafka `brokers` | 8192 |
  | CEL filters and expressions, a lifecycle rule's `match` | 16 KiB |
  | Bearer tokens, certificates and keys | 65536 |
  | Cedar policies | 256 KiB |
  | Metadata, tags and labels | 256 entries, 255 per key, 4096 per value |
  | Lists | 100 entries; 256 tag keys to delete, 1000 lifecycle rules, 1000 collections, 10000 multipart parts |

- A limit the contract already declared is unchanged.
- What is already stored is not changed and stays readable. An update that
  sends a larger value back is refused, whether or not its update mask names
  the field: leave the field out, or shorten it.
- Both SDKs' fakes (`paladintest`, `paladin.testing`) refuse the same
  requests, since they validate against the same contract.

## release/v0.10.0, sdk/python/v0.169.0, sdk/go/v0.169.0 — request text holding a control character is refused on every RPC

- Every RPC on the data, admin and IAM planes refuses a request whose
  strings hold a control character — Unicode category Cc: U+0000–U+001F,
  U+007F and U+0080–U+009F — as `INVALID_ARGUMENT`, before any handler runs.
  Tab, line feed and carriage return pass. Until now only NUL (U+0000) was
  refused this way.
- The message names the field and never its value: `key: holds a control
  character`, `metadata.value: holds a control character`. A request holding
  NUL is answered with this text too, in place of `holds a NUL character`; a
  client that matches on the old text has to change.
- Such text was stored and came back as it was sent, so an escape sequence in
  an object's metadata or in a call the audit log records ran on the terminal
  of whoever printed it.
- Every string counts, as before: singular and repeated fields, map keys and
  values, nested messages and well-known types. `bytes` fields are not
  checked. Format characters, such as the joiner inside an emoji, pass.
- What is already stored is not changed and stays readable. Writing it back
  is refused: an update that sends such metadata, tags or a display name
  again has to clean it first. So is naming it in a request: an object stored
  before release/v0.5.0 under a key holding such a character is reached by
  its resource name, not looked up by its key.
- A password holding such a character no longer signs in; an administrator
  resets it with `ResetPassword`.
- Both SDKs' fakes (`paladintest`, `paladin.testing`) refuse the same
  requests with the same text.

## release/v0.10.0 — ListSubscriptions refuses a malformed page_token

`ListSubscriptions` on the admin plane answers `INVALID_ARGUMENT` when
`page_token` is set and is not one the list returned as `next_page_token`. It
used to drop such a token and answer the first page again.

## release/v0.9.0 — ListBuckets refuses a malformed parent

`ListBuckets` on the admin plane answers `INVALID_ARGUMENT` when `parent` is
set and is not `storageBackends/{backend_id}`. It used to drop such a parent
and list the buckets of every backend. An empty `parent` still lists across
backends.

## release/v0.9.0 — more RPCs require an `Idempotency-Key`

- **Ten more RPCs answer `InvalidArgument` without an `Idempotency-Key`**, as
  `Create*` and `Issue*` already did, because repeating one silently did its
  work twice: `CapabilityService.Delegate` and `Lease`,
  `BackendService.RotateCredentials`, `ObjectService.UploadObject` and
  `CopyObject`, `MultipartUploadService.InitiateMultipartUpload`, and
  `BatchService.BatchDeleteObjects`, `BatchCopyObjects`, `BatchRestoreObjects`
  and `BatchUpdateTags`.
- The console and both SDKs already send a key on every one of these. A
  client that calls the API itself has to add the header; `UploadObject` and
  `InitiateMultipartUpload` also accept the request's `idempotency_key` field.
- An SDK call made under `WithoutIdempotencyKey` / `no_idempotency_key` to one
  of them is now refused.

## release/v0.9.0 — every soft delete records its delete marker

- In a versioned bucket, a soft delete by a batch operation or a lifecycle
  expiry now records the delete marker, as `DeleteObject` did, and a batch
  restore takes it off again; both on the transition's own transaction.
- A lifecycle expiry now announces `paladin.object.deleted` with
  `"mode": "soft"`, `"source": "lifecycle"` and the `rule` that expired it.
- A lock set or released on an object in the trash now holds the version
  that owns its bytes, not its delete marker; the database refuses a lock
  on a delete marker (migration 165).
- Migration 165 moves a lock already on an object's current delete marker
  to the version owning the object's key, merged so none weakens, and lifts
  the marker's legal hold. A lock on an older marker stays where it is,
  since which version it hid cannot be told: until an operator clears that
  hold in `object_locks` by hand, it keeps the object out of the purge, and
  `DeleteObjectVersion` and a noncurrent expiry refuse every version written
  before the marker. List
  `object_locks` on delete markers before the upgrade to see which objects
  it touches.

## release/v0.9.0 — an object's first version is recorded by its promote

- In a versioned bucket, an object's first version is now written by the
  promote itself, on its transaction, whichever path promotes it
  (`CompleteObject`, multipart completion, the storage event or the
  reconciler). An object promoted by an event or the reconciler used to get
  no version row, and one completed by RPC got it after the commit. The
  first version owns the object's storage key and takes the bucket's
  default lock.

## release/v0.9.0 — a new version takes its bucket's default lock on every path

- A new version of an object in a versioned bucket, promoted by a storage
  event or by the reconciler, is now put under its bucket's default
  retention, as one completed by `CompleteObject` was. The lock is written
  on the promote's own transaction.

## release/v0.9.0 — an upload can replace an object in a bucket without versioning

- `UploadObjectRequest.replace_existing` and
  `InitiateMultipartUploadRequest.replace_existing` (new) replace the
  object at the key in a bucket with versioning off. The answer carries a
  `version_id`, which `CompleteObject` takes back; the completion deletes
  the bytes the object read as, owes their key to the purge drainer and
  announces `paladin.object.version_deleted` with source `upload`. The
  storage event and the reconciler finish an upload that is never
  completed the same way.
- A replace is authorized as a write and a delete of the object, and is
  refused as `FailedPrecondition` while the object's current version is
  under retention or a legal hold, at the upload and again at its
  completion. An object in the trash, or with an upload in flight, still
  answers `already_exists`. In a bucket with versioning on the flag
  changes nothing: an upload to a taken key makes a version anyway, and
  versioning turned on before the completion keeps the old version.
- A share link on the replaced bytes goes `ORPHANED` with the replace.
- The Go SDK's `UploadInput.ReplaceExisting` and `MultipartInput.ReplaceExisting`,
  and the Python SDK's `replace_existing` on `upload`, `aupload`,
  `begin_multipart` and `abegin_multipart`, ask for it.
- Both SDKs now complete an upload the server answered as a new version
  with its `version_id`; an upload to a taken key in a versioned bucket
  used to complete nothing and wait for the reconciler. A retried PUT of a
  new version goes through the URL first signed, since a version's URL is
  never presigned again: past its expiry the upload fails with
  `ErrVersionURLExpired` (Go) or `VersionURLExpiredError` (Python).
- The MCP tool `paladin_upload_object` takes `replace_existing`, and
  `paladin_complete_object` takes the `version_id` the upload answered.
- Migration 164 adds `object_versions.replaces_current`.

## release/v0.9.0 — a share link serves its version through an overwrite

- A share link made on an object in a versioned bucket keeps serving the
  version it was made on after the object is written again or another
  version is restored; it used to go `ORPHANED`. It goes `ORPHANED` when
  that version is deleted, or when the object goes to the trash, and a
  restore from the trash does not revive it.
- `ShareLink.version_current` (new, output only) says whether the object
  still reads as the version the link serves. The console's Shares tables
  mark a live link on an older version, and label an orphaned link
  "Version gone".
- A link made on an object written before versions kept their own keys
  keeps the old rule and goes `ORPHANED` once the object's bytes change.
- Migration 162 orphans links on the change itself rather than at the next
  redemption: an object going to the trash or being tainted orphans every
  link to it, deleting a version orphans the links pinned to it, and a
  rewrite in place of the current version's bytes orphans the links on it.
  A link made on what is already gone is born `ORPHANED`. The migration
  orphans the links that already cannot serve: on an object in the trash or
  tainted, or pinned to a deleted version.
- Migration 163 makes a new link on a current version compare the time the
  object's bytes were written, rather than the ETag, so a link made on an
  object moved to another store by a storage migration is no longer born
  `ORPHANED`. A link that 162's backfill orphaned on a moved object stays
  `ORPHANED`; make a new one.

## release/v0.9.0 — a lifecycle rule deletes noncurrent versions

- `LifecycleRule` gains a `noncurrent_expiration` action: `after`, the time
  since a version stopped being current, and `keep_newest`, the most recent
  noncurrent versions kept whatever their age (at most 100). The lifecycle
  worker deletes the versions it expires with their bytes, announcing each
  as `paladin.object.version_deleted` with `source: lifecycle`, and leaves
  delete markers, locked versions and the versions of objects in the trash
  alone. A public bucket takes this action, unlike `expiration`.
- Migration 161 adds `object_versions.noncurrent_since`. Every version
  that is not current when it runs is dated at the migration, so a rule
  counts the age of the history that exists today from the upgrade, not
  from when each version was replaced.
- A client that builds `LifecycleRule` from its own copy of the contract
  sees the new `oneof` member as an unknown field until it regenerates; the
  console and both SDKs carry it.

## release/v0.9.0 — a storage migration moves every version

- A storage migration now copies the bytes of each object's older versions
  with the object's, verifies them, and deletes their source copies at the
  cleanup. An object with a version still `PENDING` in the bucket being
  emptied is moved only once that version is promoted or discarded, and
  such a version holds the migration's completion as an anchored upload
  does.
- An older version a migration before this one left behind keeps its bytes
  in the old bucket; the next migration of the tenant moves the object
  without them, and reading that version still fails.

## release/v0.9.0 — quotas count every version's bytes

- A tenant's and a bucket's `usage_total_bytes` now sum the bytes of every
  version with bytes of each object outside the trash, not only the current
  version's: a versioned key stores more than it did. The reconciler moves
  existing rows to the new figure on its next pass, so a tenant close to
  `max_total_bytes` with older versions may be refused uploads after it.
- `usage_object_count` and the per-day object count no longer count a new
  version as an object, and the upload check lets a new version of a live
  key through at `max_object_count` or `max_objects_per_day`. A tenant whose
  count had grown with its versions drops back to its objects.
- `DeleteObjectVersion` gives the deleted version's bytes back to the quota
  at once.

## release/v0.9.0 — deleting a version is announced

- `DeleteObjectVersion` now emits `paladin.object.version_deleted` on the
  delete's transaction, as `RestoreObjectVersion` emits
  `paladin.object.version_restored`. Its payload carries `version_id`, the
  version deleted, and, when that was the current version,
  `current_version_id`, the version the object reads as now. A subscription
  with no type filter receives it; one that filters by type names it to.

## release/v0.9.0, sdk/python/v0.162.0, sdk/go/v0.162.0 — a version can be made current again or deleted

- `RestoreObjectVersion` makes a version with bytes (`has_bytes`) the
  object's current one again: a download with no `version_id` then serves
  its bytes. It takes the object's `resource_version` (stale is `ABORTED`),
  is authorized as a write of the object (`PutObject`, capability `put`),
  and no lock blocks it. It announces `paladin.object.version_restored`.
- `DeleteObjectVersion` deletes one version and, through the purge drainer,
  its bytes. It takes the object's `resource_version`, is authorized as a
  delete (`DeleteObject`, capability `delete`), and takes
  `bypass_governance_retention` as `DeleteObject` does: a `GOVERNANCE`
  retention yields to the bypass role, `COMPLIANCE` and a legal hold do not.
  Deleting the current version makes the newest remaining version with
  bytes current.
- Both answer `FAILED_PRECONDITION` for a delete marker (`RestoreObject`
  drops it), for an object in the trash (`RestoreObject` it first), and when
  the version that would become current has no bytes in the object's bucket,
  as after a storage migration. `DeleteObjectVersion` refuses the last
  version with bytes: delete the object with `DeleteObject`.
- `Object.current_version_id` names the version the object reads as.
- MCP tools `paladin_restore_version` and `paladin_delete_version`.
- Quotas still count only the current version's bytes.

## release/v0.9.0, sdk/python/v0.161.0, sdk/go/v0.161.0 — a download can read an older version

- `DownloadObjectRequest` and `PresignDownloadRequest` take `version_id`:
  the URL reads that version's own bytes and, with `require_etag_match`, is
  bound to its ETag. Empty reads the current version, as before. The
  response's object is the object as it is, whichever version was read.
- A delete marker, a version recorded before versions had keys of their
  own, a version of another object, or no version by that id answers
  `NOT_FOUND`; an id that is not a UUID answers `INVALID_ARGUMENT`. The read
  is authorized as a read of the object, with no action of its own.
- `ObjectVersion.has_bytes` says whether a version can be downloaded.
- An object in the trash reads no version, as before: `RestoreObject` it
  first. After a storage migration only the current version's bytes are in
  the new bucket; an older version's URL reads nothing there until a later
  release moves every version.

## release/v0.9.0 — a multipart upload to an existing key makes a new version

- In a bucket with versioning on, `InitiateMultipartUpload` to a key that
  exists no longer answers `ALREADY_EXISTS` for an `AVAILABLE` object: it
  opens the upload of a new version under a key of its own. The `upload_id`
  names the version; `PresignPart`, `ListParts`,
  `CompleteMultipartUpload` and `AbortMultipartUpload` take it as before.
  The completed version is current and serves `DownloadObject`.
- Aborting the upload, or its expiry, discards the version and leaves the
  object as it was. Such an upload is refused `FAILED_PRECONDITION` while
  the collection is bound to another bucket than the one the object's bytes
  are in; in a bucket with versioning off it still answers `ALREADY_EXISTS`.
- Migrations 158 to 160 add `multipart_uploads.version_id`, which a
  discarded version's session is deleted with, owing its storage upload's
  abort, and an index on it.

## release/v0.9.0 — an upload to an existing key makes a new version

- In a bucket with versioning on, `UploadObject` to a key that exists no
  longer answers `ALREADY_EXISTS` for an `AVAILABLE` object: it signs the
  URL for a new version under a key of its own and answers its id in
  `UploadObjectResponse.version_id`. Pass it back in
  `CompleteObjectRequest.version_id`; the storage event at that key, or the
  reconciler once the URL has expired, promotes it too. The promoted version
  is current and serves `DownloadObject`.
- Such an upload is refused `FAILED_PRECONDITION` while the collection is
  bound to another bucket than the one the object's bytes are in.
  In a bucket with versioning off, an upload without `replace_existing`
  still answers `ALREADY_EXISTS`.
- Migrations 155 to 157 add `state`, `presign_expires_at`,
  `upload_bucket_id` and `sequencer` to `object_versions`, an index on
  pending versions, and purge debts for the keys of an object's other
  versions when it is deleted.

## release/v0.8.0 — config keys that nothing read are removed

These keys were declared, defaulted and shipped in every config, and no code
read them. The loader rejects unknown keys, so a config or chart override that
still sets one is refused at load: delete it.

- `middleware.timeouts` (`fast_operation`, `default_operation`,
  `s3_operation`, `long_operation`): no per-RPC deadline was ever applied.
- `middleware.cache` (`enabled`, `max_size`, `ttl`): there is no such cache.
- `middleware.idempotency` (`enabled`, `ttl`): Idempotency-Key replay is always
  on and keeps a response for 24h, whatever this said.
- `middleware.rate_limit.burst`, `max_tenants`, `cleanup_ttl`,
  `cleanup_interval`: they sized the in-memory buckets that the Postgres and
  Valkey backends replaced (ADR-0046).
- `max_body_bytes` and `request_id_header` on every listener
  (`api.server.data`, `api.server.iam`, `admin.server`, `session.server`,
  `worker.ops`, `dispatcher.ops`): no body cap was applied, and the request id
  is always read from `X-Request-Id`. `ingest.webhook.max_body_bytes` is read and stays.
- `cors_allowed_origins` on every listener: no listener ever sent a CORS
  header on its account, whatever it named. The console reaches the planes
  through its session role; the OAuth token endpoint's CORS stays
  `auth.oauth.token_endpoint_allowed_origins`.
- `ingest.nats.tls`: the NATS driver dials with `ingest.nats.url` and the
  token alone. Use a `tls://` URL to connect over TLS.
- `security.log_sensitive`, and with it the `security` block: no secret is ever
  logged. An empty `security:` in a values file is refused too.

## release/v0.8.0 — share links

- New `paladin.data.v1.ShareLinkService` (`CreateShareLink`, `GetShareLink`,
  `ListShareLinks`, `RevokeShareLink`), off until `features.share_links` is
  `true`. With it on, `share.public_url` must name the share origin, a host
  of its own that serves only `/s/` (ADR-0053); the data plane answers that
  host on the same listener.
- Migration 151 adds `share_roots`, `share_links` and
  `share_link_sessions`, each under the tenant RLS policy.
- `limits.share` bounds a link: `max_ttl` (default 7d, at most 90d),
  `root_ttl` (365d), `redirect_ttl` (60s), `session_window` (30m),
  `min_throughput` (1048576 bytes per second), `max_redirect_ttl` (1h) and `max_active`
  (1000 live links per tenant).
- Migration 152 adds `quotas.max_share_links_active`: a tenant's own
  ceiling on its live links, set through `SetQuota` (mask path
  `max_share_links_active`, refused on a bucket quota), the console's quota
  page or `paladin_set_quota`. Absent, `limits.share.max_active` applies.
- A redemption charges `limits.share.charge_per_download` against the link's
  budget, every ancestor's and the tenant's, once per download session.
  Unset, it is `capability.charge_per_request_amount` (0 by default, so
  nothing is charged until one is set). A tenant budget that cannot pay
  answers 503 and leaves the link unspent.
- Three Cedar actions, `CreateShareLink`, `ListShareLinks` and
  `RevokeShareLink`, are permitted by the builtin policy inside the
  caller's own tenant; a capability needs the `share` op.
- MCP: `paladin_list_share_links`, `paladin_get_share_link` and
  `paladin_revoke_share_link` are in `agent_safe`; `paladin_create_share_link`
  is in `admin` only. `paladin_revoke_*` left `DefaultAlwaysDeny`: no other
  tool matches it, and revoking a link only takes access away. An operator
  list in `mcp.always_deny` that keeps it hides the revoke tool.
- SDKs: Go `paladin.Share` and Python `paladin.share` / `ashare` create a
  link; `DataPlane.ShareLink` (Go) and `data.share_link` (Python) are the
  generated client.

## release/v0.8.0 — collection administration authorizes a caller with its own tenant

- Collection administration (`CreateCollection`, `GetCollection`,
  `UpdateCollection`, `DeleteCollection`, `ListCollections`,
  `BindCollectionToBucket`) now gives Cedar the caller's own tenant, as every
  other authorization site and `SimulateAuthz` already did. A platform admin
  or tenant provisioner acting on another tenant's collection used to carry
  that tenant's id and membership into the decision.
- A tenant policy that compares `principal.tenant_id` with
  `resource.tenant_id`, or names `principal in Tenant::"…"`, now treats such a
  caller as an outsider on collections too: a forbid of outsiders refuses it,
  and a member-only permit no longer admits it. The built-in permits for
  `platform.admin` and `platform.tenant-provisioner` are role-based and
  unaffected.

## release/v0.7.0, sdk/python/v0.157.0, sdk/go/v0.157.0 — RestoreObjectVersion and Object.current_version are removed

`RestoreObjectVersion` moved the object's current-version pointer and
nothing else: a version keeps no bytes of its own, so the object went on
serving its latest content, size and ETag after a "restore". The RPC is
removed, and with it `Object.current_version` (field 25, now reserved), the
MCP tool `paladin_restore_version` and the console's Restore action on a
version. `ListObjectVersions` and `GetObjectVersion` are unchanged; a
version's `is_current` still marks the latest one.

A client calling `RestoreObjectVersion` now gets `unimplemented`; one reading
`current_version` reads nothing. To bring a trashed object back, use
`RestoreObject`. Versions that keep their bytes, with a restore that returns
them, are planned: BACKLOG.md, "Object versions keep their own bytes".

## release/v0.7.0, sdk/python/v0.156.0, sdk/go/v0.156.0 — the Go test fake lists only collections that exist

`paladintest.Server` listed any collection, the same empty page for one that
existed and one that did not. As the server now does, listing a collection
that does not exist is `not_found`. In the fake a collection exists once the
test names it with `Collection` or `PublicCollection`, bootstraps it with
`EnsureTenantStorage`, or puts an object in it; a `paladin.CollectionName`
built by hand and never used is not found. A malformed `parent` is
`invalid_argument`.

## sdk/python/v0.156.0, sdk/go/v0.156.0 — the Python test fake lists only collections that exist

`paladin.testing.FakePaladin` listed any collection, the same empty page for
one that existed and one that did not. As the server now does, listing a
collection that does not exist raises `NotFoundError`. In the fake a
collection exists once the test names it with `fake.collection()` or
`fake.public_collection()`, bootstraps it with `EnsureTenantStorage`, or puts
an object in it; a `CollectionName` built by hand and never used is not
found. A malformed `parent` is refused as `InvalidArgumentError`.

## release/v0.7.0, sdk/python/v0.156.0, sdk/go/v0.156.0 — an object names its current version

`Object` has a new output-only field, `current_version`: the resource name of
the version the object reads as (`{object name}/versions/{version_id}`, as
`ListObjectVersions` names it). `GetObject`, `LookupObject` and `ListObjects`
fill it; it is empty for an object with no versions recorded. Before, only
`ListObjectVersions`' `is_current` said which version was current. The
console shows it as "Current version" on the object's Specs.

## release/v0.7.0 — CreateBucket refuses configuration it does not write

`CreateBucket` ignored a bucket's `versioning`, `object_lock`,
`lifecycle_rules` and `replication` without a word: a bucket asked for with
versioning was created without it. A create that sets any of them to a
non-empty value is now refused with `invalid_argument`, naming the RPC that
sets it (`SetVersioning`, `SetObjectLock`, `SetLifecycleRules`,
`SetReplication`). Each has its own authorization and preconditions, so a
client creates the bucket first and then calls it. Empty values — an empty
message or list — are still accepted.

## release/v0.7.0 — MCP tool results are the API's JSON

The MCP bridge wrote a tool's result as `encoding/json` over the generated
Go structs: a oneof under its Go wrapper name (`"Result"`, a
`"BudgetUnreadable"` key), an enum as its number and a
`google.protobuf.Any` as `type_url` plus base64 bytes. Results are now
protojson with the `.proto` field names — oneof arms by their field name,
enums by name, an `Any` unpacked under `@type`, timestamps as RFC 3339
strings, 64-bit integers as strings (`"requeued": "3"`), and a zero
scalar written rather than left out. A script that
read a tool's result by the old keys or numeric values reads the new ones.

## release/v0.7.0 — a new quota starts at the scope's stored usage

`SetQuota` on a tenant or a bucket that had no quota created the row with
`usage_total_bytes` and `usage_object_count` at 0, and both the response
and the upload check read that 0 until the usage reconciler's next tick. The
new row now starts at what the scope already stores — its `AVAILABLE`
objects, counted as the reconciler counts them. Updating an existing quota
keeps its stored usage, and the daily counters still start at 0.

A bucket's usage spans every tenant with a collection on it. A platform
admin's `SetQuota` counts all of them; a bucket admin's counts its own
tenant's objects, and the reconciler brings the row to the whole bucket on
its next tick.

## release/v0.7.0 — reads over a missing collection answer not_found

`ListObjects` (its folders and facet counts included), `CountObjects` and
`ListDistinctTags` answered an empty success for a collection that does not
exist, the same answer an empty collection gets. They now answer
`not_found`, once the caller's authorization has passed; a caller the
policy denies is still denied, and learns nothing of which collections
exist. A client that listed a collection it had not created yet and read
the empty page as "nothing there" now has to handle `not_found`.

## release/v0.7.0 — restoring a version of a trashed object restores the object

`RestoreObjectVersion` on a soft-deleted object made the version current and
left the object `DELETED`. It now takes the object out of the trash first,
with `RestoreObject`'s own checks (its authorization, retention and a live
object under the same key), then makes the version current. A restore that
`RestoreObject` would refuse is refused the same way, and the version stays
where it was.

## release/v0.7.0 — a path that is not a procedure is a 404 on every plane

A request to a path no procedure could have — `GET /`, a probe, a browser —
was answered `501 Not Implemented` and logged at error. It is now a plain
`404`. A call to a procedure the release does not serve is still
`unimplemented` (HTTP 501), and is logged at warn rather than error.

## release/v0.7.0 — a refused multipart part list is `failed_precondition`

`CompleteMultipartUpload` with a part list the object store refuses (an ETag
it never issued, parts out of order, a part below the minimum size, parts
that never landed) answered `internal`. It now answers `failed_precondition`:
list the parts that landed and complete with their ETags. Any other store
failure is still `internal`.

## release/v0.7.0 — `paladin_update_object` advertises only the fields it changes

The MCP tool no longer offers `content_type`, which `UpdateObject` has always
refused, and `update_mask` is now required in its schema, as the RPC already
required it; an empty mask is refused before the call. A client that sent
any of these got an error before and gets one now; nothing that worked
changes.

## release/v0.7.0 — SimulateAuthz honours the principal's tenant

- `principal_tenant_id` is read. A simulated principal of another tenant than
  the resource's is denied unless `principal_roles` includes `platform.admin`,
  and a platform admin is evaluated as of its own tenant. It used to be
  answered as a member of the resource's tenant, so an invented tenant was
  allowed. Leaving the field empty asks as before.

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

## release/v0.7.0 — audit filters on actor tenant and errors narrow in SQL

- **Audit list filters on `actor_tenant_id` and `is_error` push down**, to
  the list and to its facet counts alike. The outcome facet now counts only
  the outcome an `is_error` filter keeps. No API change.
- **Migration `150`** teaches `audit_hint_value` the two fields; nothing to
  do.

## release/v0.7.0 — object filters on size and commit time narrow in SQL

- **Object list filters on `size_bytes`, `committed_at` and `updated_at`
  push down.** A filter such as `size_bytes > 0` or a `committed_at` range
  used to read the collection a page at a time. No API change.
- **Migration `149`** replaces `search_object_ids` with a version taking these
  bounds; nothing to do. The new parameters have defaults, so pods of the
  previous release keep listing objects until they are replaced.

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

## release/v0.5.0 — purges no longer referee a shared storage key

- A purge deletes its debt's key at once: the key was the deleted row's own
  (ADR-0052), so it no longer waits on, or spares the bytes of, a newer object
  at the same path. The object path lock is gone.
- Every writer records a row's storage key itself. Migration 144 drops the
  triggers that filled a missing key in the earlier layout; an insert into
  `objects`, `multipart_uploads` or `pending_purges` without one is refused.
- Migration 144 refuses to apply while a purge or multipart abort debt names
  a key a live object holds, which only a release before ADR-0052's stage 2
  writes. Upgrading from one, the earlier release's pods keep paying those
  debts while the migration is refused; run it again once they are gone.
  Until the rollout ends, those pods cannot create objects: they write no
  key.

## release/v0.5.0 — a versioned bucket records its objects' versions

- With versioning on, every completed upload and soft delete now records a
  version. The row named no tenant, the row-level security check refused it,
  and the failure was only logged ("object side effect not written"), so no
  version had been recorded on any deployment that runs under RLS.
- A version's tenant is its object's, read from the object row as it is
  written. Versions created before this release do not exist and are not
  backfilled: the history of an object starts with its next write.

## release/v0.5.0, sdk/python/v0.155.0, sdk/go/v0.155.0 — an object version no longer carries a storage path

- `ObjectVersion.storage_path` (field 5) is removed and reserved. It held the
  object's key, not a storage location: a version keeps no bytes of its own
  (ADR-0051). The path of an object's bytes is `Object.placement.storage_path`.
- A client that read the field gets an empty string from an older stub and a
  compile error from a regenerated one. JSON responses no longer include
  `storagePath` on a version.
- Migration 143 drops `object_versions.storage_path`.
- The console's version details no longer show an "S3 key" row.

## release/v0.5.0 — every new object's bytes are at a path of its own

- A new object's bytes are stored at `<tenant>/_<object id>/<key>` (ADR-0052),
  and its row records the path. A permanently deleted object's upload URL can
  no longer refuse, displace or overwrite a newer upload at the same key.
- `Object.public_url` of a new object in a public collection is under that
  path; the key stays its last segments. An object deleted and created again
  at the same key gets a new URL.
- `Object.placement.storage_path` reports the path the row records: the new
  layout for new objects, the earlier `<tenant>/<collection>/<key>` for
  objects stored before this release, which keep their paths and URLs.
- A storage event naming a bucket path finds the object whose row records
  that path. An event naming `tenants/<id>/collections/<c>/objects-by-key/<k>`
  still finds the object by its name.
- A bucket's contents are no longer grouped by collection for new objects:
  the collection is in the row, not in the path.

## release/v0.5.0 — a storage migration's move keeps an object's version

- A storage migration's move that records a different ETag for the copy no
  longer bumps the object's `resource_version` (migration 141). A client's
  compare-and-set made with the version it read before the move still
  applies; the object's `etag` may differ at the same version.

## release/v0.5.0 — a bucket cannot replicate into itself

- `SetReplication` refuses a `replication.destination_bucket` naming the
  bucket itself, with `INVALID_ARGUMENT`. The worker copied each object onto
  its own key, and deleted a copy that did not match, the source's bytes
  with it. A bucket already set so keeps the setting until it is changed:
  check each bucket with `replication.enabled` and point it elsewhere.

## release/v0.5.0 — the console edits a bucket's replication settings

- The bucket Replication tab turns replication on and off, picks the
  destination from the registered buckets and edits the filter, checked
  against the `Object` schema as it is typed. A save that leaves the bucket
  replicating with anything changed asks first, since the worker then queues
  every object of the bucket again; turning replication off asks too.
- A CEL field in the console (lifecycle match, replication filter, event
  subscription filter) reads as validating, and holds its form's submit,
  from each edit until the server has checked that text.

## release/v0.5.0 — operators see and redrive a bucket's failed replicas

- `BucketService.ListFailedReplicas` lists a bucket's failed replicas: the
  objects whose last copy to the replication destination (or, for a purged
  object, the delete of its replica) failed and that are still waiting to be
  tried. Each carries its tenant, collection and key, its failed attempts,
  the last error as the storage backend reported it, its next attempt, and
  whether a worker is trying it now. Paged by `page`, filtered by CEL over
  the new `FailedReplica` schema, narrowed by `tenant_id`.
- `BucketService.RedriveReplicas` makes one failed replica, or every failed
  replica of the bucket (`all_failed: true`), due now instead of at the end
  of its backoff of up to six hours. A replica that is not failed is left
  alone, so a redrive can be repeated; the answer counts the replicas made
  due. A bucket with replication off or naming no destination refuses it
  with `FAILED_PRECONDITION`.
- Both are for `platform.admin` and `bucket.admin` only: listing takes
  `ReadBucket` on the bucket, a redrive `ConfigureReplication`.
- The console's bucket Replication tab, a placeholder until now, shows the
  bucket's replication settings and its failed replicas, with a Redrive for
  each and for all of them, each asked for in a confirmation first.
- Migration `140` builds a partial index on the failed rows of
  `object_replicas`, concurrently.

## release/v0.5.0 — a deleted object's upload URL no longer leaves bytes behind

- Deleting an object whose upload URL is still valid — a permanent delete, the
  trash emptying, or `CompleteObject` discarding an upload whose bytes broke
  its registration — now records a purge debt for that URL's key, due once the
  URL has expired by `worker.jobs.reconciler.write_settle_grace`. The purge
  drainer then deletes whatever the URL wrote after the delete, unless a newer
  object owns the key in that bucket. Migration 139 adds
  `pending_purges.writable_until` and the trigger that records it.
- Such a debt announces nothing: `paladin.object.purged` still fires once per
  purged object, from the object's own debt.
- These debts do not hold a bucket: `DeleteBucket` neither counts nor
  refuses on them, and the bucket's delete removes them, logging how many.
  What a URL signed for the bucket writes after that is the operator's, like
  the rest of the bucket's contents. A debt for an object's own bytes still
  refuses the delete, as before.
- The purge drainer now reads `worker.jobs.reconciler.write_settle_grace`,
  and has to run (`worker.jobs.purge_drain.interval`, on by default): every
  discarded upload, multipart abort and failed copy now leaves a debt too, and
  with the drainer off they accumulate and hold their buckets.

## release/v0.5.0 — storage migration refusals say what holds them

- `CancelTenantStorageMigration` behind an object move or a cleanup delete
  that holds the migration past the database's `lock_timeout` is
  `UNAVAILABLE`, worth a retry, not `INTERNAL`; the message names the move
  in flight, and nothing changed.
- A rollback whose collection the bucket rules refuse to bind back to the
  source is recorded on the migration (migration 136) and reported as
  `StorageMigrationStatus.refused_collection`, shown on the console's
  storage-migration card. The worker logs it at Error once and tries again
  every ten minutes rather than every tick; `CancelTenantStorageMigration` on
  such a migration is `FAILED_PRECONDITION` naming the collection, not
  `INTERNAL`.
- `DeleteBucket` of a bucket a storage migration in flight holds names the
  migration's state and the way out — cancel it, or let it finish (or its
  rollback end) — instead of "remove those first"; the text is the same
  when the database's guard refuses the delete (migration 137).
- `MigrateTenantStorageLayout` retrying a failed migration whose dedicated
  bucket was deleted takes the `target_backend_id` asked for (or the
  source's backend when none is), instead of refusing every backend named.

## release/v0.5.0, sdk/python/v0.153.1, sdk/go/v0.153.1 — a finished storage migration no longer holds its buckets

- A `failed` or `cleaned` storage migration no longer refuses the delete of
  its buckets: `DeleteBucket` on a migrated tenant's dedicated bucket, or on
  the shared bucket a tenant migrated off, goes through once nothing else
  holds it, and a migrated tenant can be purged. Migration 135 makes the
  migration's bucket references `ON DELETE SET NULL` and guards them with a
  trigger while the migration is `provisioning`, `moving`, `completed` or
  `rolling_back`; `DeleteBucket` then still answers `FAILED_PRECONDITION`,
  naming the storage migration.
- `PreviewPurgeTenant` reports a new blocker kind,
  `PURGE_BLOCKER_KIND_STORAGE_MIGRATION`, for a migration in flight, and
  `PurgeTenant` refuses it with `FAILED_PRECONDITION`: restore the tenant,
  cancel the migration or let it finish, then trash and purge it.
- A migration whose bucket was deleted reports that bucket as empty in
  `GetTenantStorageMigration`; a retry provisions the dedicated bucket anew.

## release/v0.5.0 — a storage migration's switch is one transaction

- A storage migration points the tenant's collections, default binding and
  layout at the dedicated bucket in the same transaction that moves it to
  `moving`, and back at the shared bucket in the one that moves it to
  `rolling_back`, the worker's rollback and a cancel alike. An upload made
  right after the switch is signed for the new bucket; it used to be signed
  for the old one until the next pass, up to a worker interval later.
- A collection the schema refuses to move now fails a migration still in
  `provisioning`, with nothing pointed at the dedicated bucket.
- Each repoint is logged at INFO with the tenant, both buckets and the
  collections repointed.

## release/v0.5.0, sdk/python/v0.153.0, sdk/go/v0.153.0 — an operator can cancel a storage migration

- `CancelTenantStorageMigration` (admin `TenantService`) cancels a tenant's
  storage migration at the `resource_version` read from
  `GetTenantStorageMigration`. A `provisioning` migration fails at once; a
  `moving` or `completed` one rolls back — every object moves back to the
  shared bucket and new uploads go there again — and ends `failed`,
  retryable with `MigrateTenantStorageLayout`. The migration's `error`
  records who cancelled it. A migration `rolling_back`, `failed` or `cleaned`
  answers `FAILED_PRECONDITION`, a stale version `ABORTED`. Authorised as
  `MigrateTenantStorageLayout` is, and audited.
- `StorageMigrationStatus.resource_version` is new (migration 134): it moves
  with every change of state, never with a pass's progress.
- The console's storage migration card has a **Cancel migration** action,
  confirmed before it runs.
- The cleanup of a completed migration's source copies now deletes each one
  while holding the migration row, so a cancel waits for a delete in flight.

## release/v0.5.0 — the reconciler announces the writes it finds

- An upload the reconciler promotes after its completion never came, and a
  later write through its URL that no storage event reported, now reach
  event subscribers as `paladin.object.uploaded`, with `source` set to
  `reconciler`. They used to reach none. A promote another producer made
  first, or a settle that finds the bytes the object records, is not
  announced again.

## release/v0.5.0 — every object row is placed or anchored

- Migrations 132 and 133 make an object's placement a schema guarantee
  (ADR-0051): a `PENDING` row must name the bucket its upload URL is signed
  for, and any other row the bucket its bytes are in. Rows an older binary
  left without them are placed in, or anchored to, their collection's bucket
  first. Upgrade from a release that already records placement (migration
  123 onward): a binary from before it, still serving while the migration
  runs, would have its promotes refused.
- `DeleteBucket` now refuses, with `FAILED_PRECONDITION` naming objects, a
  bucket an upload is still anchored to. It used to delete the bucket and
  clear the anchor.

## release/v0.5.0 — a rolled-back storage migration keeps passing after it fails

- A storage migration that rolled back keeps running its passes while it is
  `failed`, until it settles: an upload or a collection that read the
  tenant's dedicated bucket before the switch back and was created after the
  rollback ended is moved back to the shared bucket. The passes stop once
  nothing of the tenant is left in the dedicated bucket and
  `worker.jobs.storage_migration.source_copy_retention` (by default
  `limits.presign.max_ttl`) has passed since the rollback ended. A
  regenerated or part URL for the dedicated bucket is bounded by the
  rollback's write deadline until then.
- The state stays `failed` and `MigrateTenantStorageLayout` retries it as
  before. A migration that failed while its bucket was provisioned is not
  passed.
- Migration 131 adds `tenant_storage_migrations.settle_after` and
  `settled_at`, and takes every migration already `failed` as settled.

## release/v0.5.0 — a storage migration completes once its URLs have expired

- A migration no longer waits `limits.presign.max_ttl` plus
  `worker.jobs.reconciler.min_object_age` after it starts moving. It
  completes once nothing of the tenant is placed in or anchored to the
  source, no multipart session is open there and nothing is bound to it:
  usually a few minutes after the last upload URL signed for the source
  expires. A pending upload to the source still holds it until it completes
  or the reconciler discards it, `min_object_age` past its URL's expiry.
- New key `worker.jobs.reconciler.write_settle_grace` (default `5m`): how
  long past its URL's expiry a promoted object's upload anchor is settled.
  It used to be `min_object_age`, which stays the grace of a pending upload.
  Raise it with `limits.max_object_size` if clients upload slowly.
- New key `worker.jobs.storage_migration.source_copy_retention` (default
  `limits.presign.max_ttl`): the least a completed migration keeps the
  source copies, for GET URLs signed before their objects moved. The
  operator's `cleanup_retention_seconds` can only lengthen it.
- A completed migration keeps passing until it is cleaned: an upload a
  request anchored to the source after the completion is moved, a
  collection bound there is pointed at the target, and the cleanup waits for
  them. Regenerated and part URLs for the source stay bounded by the write
  deadline until the migration is cleaned.
- No key is removed. Ship the schema with the binary: the loader refuses the
  new keys before it.

## release/v0.5.0 — the old storage-migration bookkeeping is dropped

- Migration 130 drops what the rebind-at-an-instant migration kept: the
  tables `storage_migration_caught_up`, `storage_migration_copied_back` and
  `storage_migration_source_etags`, and the columns `rebound_at`,
  `rebound_back_at`, `copy_started_at`, `rollback_cursor_at` and
  `rollback_cursor_id` of `tenant_storage_migrations` (ADR-0051). A binary
  from before stage 2 of ADR-0051 fails its migration queries once it runs;
  deploy this with the release that carries it.
- It also places every promoted object and anchors every pending upload
  that an older binary wrote without them.
- `MigrateTenantStorageLayout` on a `dedicated` tenant whose migration
  failed no longer starts a rollback: a failed migration now always leaves
  its tenant `shared`, and the call is refused as for any dedicated tenant.

## release/v0.5.0 — a storage migration moves objects one by one

- A tenant's storage migration no longer rebinds every collection at one
  instant (ADR-0051). Once its dedicated bucket is ready it enters the new
  state `moving`: the tenant's private collections and default binding point
  at the target and `storage_layout` is `dedicated` at once, so new uploads
  go there, and each pass of the worker copies the objects still in the
  source, verifies each copy and moves its placement. `rebinding` and
  `verifying` are gone; migration 127 resumes a migration found in
  `copying`, `rebinding` or `verifying` as `moving`.
- A migration completes only once nothing of the tenant is left in or
  anchored to the source. The source copies are then kept until the later of the retention the
  operator asked for and `worker.jobs.storage_migration.source_copy_retention`
  (by default `max_ttl`), so a GET URL signed before an object
  moved keeps working until it expires.
- A rollback moves the objects back the same way. It starts when the target
  bucket leaves `ready`, the schema refuses to move a collection, or moves
  fail their verification on five passes in a row; the migration ends
  `failed`, the tenant `shared`, and is retried with
  `MigrateTenantStorageLayout` as before. `objects_copied` counts the moves
  of the current direction, `objects_total` the moves plus what is still to
  move.
- An upload's anchor (the bucket its URL was signed for) is kept after its
  promote until the URL has expired; the reconciler then HEADs the bucket
  once, clears the anchor, and records any write through the URL that no
  storage event reported. A storage event is applied only when it comes
  from that bucket; one from any other bucket is acknowledged and changes
  nothing. Migration 127 anchors every pending upload and every promoted
  object whose URL is still valid; 128 indexes the anchors by URL expiry
  concurrently. Moving an object or clearing its anchor no longer changes
  its `resource_version` (migration 129).
- `CompleteObject`, a multipart completion and the reconciler promote an
  upload in the bucket its URL was signed for and no longer copy it into
  the collection's current bucket. A regenerated upload URL is signed for
  that same bucket. While a migration empties a bucket, a regenerated or
  part URL for it expires by the migration's write deadline, and past it is
  refused with `FAILED_PRECONDITION` ("start a new upload").
- `CreateCollection` no longer refuses a collection bound to a bucket a
  migration has left (`ABORTED`); the migration's next pass moves it.

## release/v0.5.0 — an object is read from the bucket its bytes are in

- Every object now records the bucket its bytes are in
  (`objects.placement_bucket_id`, ADR-0051). Migration 123 adds the column,
  124 backfills it from each object's collection binding, and 125 builds an
  index on it concurrently. A pending upload is placed nowhere until its
  bytes are confirmed.
- Downloads, presigned GETs, copies and batch copies (their source), the
  check a restore makes, permanent deletes with their purge debt, and the
  trash's hard delete now resolve an object's bytes by its placement, and
  the bucket gate decides on that bucket's state. While no storage migration
  runs the placement is the collection's bucket, so nothing changes.
- Bucket replication copies the objects whose bytes are in the bucket, read
  from there, rather than the objects of the collections bound to it
  (migration 126). An object is queued again when its bytes move to another
  bucket; rebinding a collection no longer queues its bucket again, since it
  moves no bytes.
- After `BindCollectionToBucket` points a collection at another bucket, its
  existing objects keep being read from the bucket that holds them; until
  now they were looked for in the new bucket, which does not. New uploads go
  to the new bucket. The placement an authorised reader sees
  (`Object.placement`) is the bucket the bytes are in.

## release/v0.5.0 — a storage migration's cleanup keeps a source write no event has recorded

- Migration 120 adds the `storage_migration_source_etags` table: the ETag
  the source bucket reported for each object key just before the migration
  copied it. The copy and the catch-up now read it with one extra HEAD per
  object.
- The cleanup of a completed migration no longer deletes a source copy
  whose ETag differs from the one the copy read, for a live object whose
  last recorded write predates the rebind: that is an overwrite whose
  storage event has not arrived. It is kept and logged at Warn ("cleanup:
  the source holds a write the copy did not take …"), and the migration
  stays `completed` until the event moves the write into the dedicated
  bucket; the next pass then deletes the source copy.
- If no event will move the write — it was dropped, or the ingest skipped
  it ("late source write not moved"), as it does for every SeaweedFS event,
  which carries no sequencer — the migration stays `completed` and the line
  repeats on every pass, naming the key, with a HEAD of each of the
  tenant's objects. The source keeps the bytes; nothing is lost.
- A migration that copied before this release has no recorded ETags. Its
  cleanup behaves as before.

## release/v0.5.0 — a late target write after a storage migration's rollback is moved

- Migration 119 adds `tenant_storage_migrations.rebound_back_at`: when a
  rolled-back migration rebound the tenant's collections back to the source.
  The rebind back sets it; a retry clears it.
- A storage event for an overwrite in a rolled-back migration's dedicated
  bucket that is delivered after the rebind back is no longer skipped: the
  ingest copies the object's bytes into the source bucket and promotes them
  there, logged as "late source write moved into the collection's bucket".
  It is skipped, logged at Info, when the event's time is missing, earlier
  than a minute after the migration's rebind (the migration's own copies
  raise such events, and the store's clock is not the database's), or taken
  from the ingest's own clock because the payload carried none; when the
  object was written since the rebind back; or once the dedicated bucket is
  being deleted or the migration is retried.

## release/v0.5.0 — bucket replication copies objects

- With `worker.jobs.replication.enabled: true`, the replication worker now
  copies each replicated bucket's objects to its
  `replication.destination_bucket`, on the same backend or another. It used to
  log what it would copy and copy nothing. Check each bucket with
  `replication.enabled` before deploying: its destination must be a
  registered bucket, ready, on an enabled backend that is not draining, or
  the bucket is deferred every tick.
- The first pass over a replicated bucket copies every `AVAILABLE` object in
  it, however old; so does the first pass after its destination or filter
  changes. Expect that traffic on the first deploy.
- An object rewritten in place is copied again.
- A purged object's replica is deleted from the destination — a permanent
  delete, the trash's expiry, or its tenant's purge. A move to the trash
  keeps the replica.
- A replica keeps its source's `Cache-Control`, `Content-Disposition`,
  `Content-Encoding`, `Content-Language`, content type and user metadata,
  across backends as well as within one.
- `worker.jobs.replication.lookback_window` is removed; delete it from any
  values or config that set it, since the strict loader refuses an unknown
  key.
- `SetReplication` refuses a `filter` that does not compile as CEL, with
  `INVALID_ARGUMENT`. A stored filter that does not compile stops its
  bucket's replication, logged at ERROR, until it is fixed.
- Migrations 121 and 122 add triggers on `objects` and `buckets` and drop
  `replication_state`. See ADR-0050.

## release/v0.5.0 — the remaining storage migration windows are closed

- A storage event for an overwrite in a migration's source bucket that is
  delivered after the migration rebound the collection is no longer skipped:
  the ingest copies the object's bytes into the collection's new bucket and
  promotes them there, logged as "late source write moved into the
  collection's bucket". It is skipped, logged at Info, when the object was
  written in the new bucket since the rebind. An event delivered after the
  migration's cleanup deleted the source copy is logged at Error: those bytes
  are gone. The `serve ingest` role now copies objects between buckets, with
  the storage credentials it already uses for its HEADs.
- Every promote now holds a transaction-scoped advisory lock for its tenant,
  shared; starting or retrying a storage migration, and handing a stuck one
  to the rollback, takes it exclusively, so the start waits for the
  tenant's promotes in flight.
- `CreateCollection` for a private collection answers `ABORTED` ("a storage
  migration moved the tenant's collections away from this bucket; retry")
  when it names the bucket the tenant's storage migration has just moved its
  collections away from: the source between the rebind and the cleanup, or
  the dedicated bucket after a rollback. A retry that names no bucket
  resolves the tenant's new default binding. A creation racing the rebind
  is now moved with the tenant's other collections.
- A rolling-back migration records each object it copies back (migration
  118 adds the `storage_migration_copied_back` table) instead of walking a
  cursor, and logs each pass with its counts. An object whose upload
  committed while a batch ran is no longer left in the dedicated bucket
  alone. A migration that is rolling back when this ships copies back
  everything written since its rebind again; the copies are same-key and
  harmless. `tenant_storage_migrations.rollback_cursor_at` and
  `rollback_cursor_id` are no longer read.

## release/v0.5.0 — writes that race a storage migration's rebind are not lost

- A completion, a copy or a storage event that promotes an object now
  checks, on the promote's own transaction, that the object's collection is
  still bound to the bucket its bytes were found in. When a storage
  migration rebound the collection in between, the promote is refused:
  `CompleteObject` and `CopyObject` answer `UNAVAILABLE` ("the collection
  moved to another bucket while the object was written; retry"), and a
  retry moves the upload into the new bucket. A batch copy item fails the
  same way and can be retried. A storage event the rebind overtook is
  skipped with a warning, and the reconciler settles its upload.
- A multipart upload initiated before a storage migration's rebind and
  completed after it is moved into the collection's new bucket before it is
  promoted; it was lost at the migration's cleanup. Its `etag` is the one the
  new bucket reports for the moved copy. A move that fails answers
  `UNAVAILABLE`; the object stays pending and the reconciler settles it once
  the session's deadline passes.
- A migration's cleanup deletes an object's copy in the source bucket only
  once the target holds it at its recorded size, carrying it to the target
  first when only the source does. A copy neither bucket holds as recorded
  is kept and logged at Error, and the migration stays `completed` until it
  is resolved.
- Before a migration rebinds a tenant it copies again every object written
  since its copy started (migration 116 adds
  `tenant_storage_migrations.copy_started_at` and the
  `storage_migration_caught_up` table; 117 builds an index on
  `objects (tenant_id, bytes_written_at)` concurrently). The migration stays
  in `rebinding` while it catches up, logging each pass with its counts, and
  a rebind refused by writes since the last pass is logged at Warn. Objects
  uploaded or overwritten behind the copy's cursor no longer roll the
  migration back or leave the tenant reading older bytes. The verify also
  checks such an object's write time and its ETag against the catch-up's
  copy, not its size alone. A migration already past its copy when this
  ships has no `copy_started_at` and counts from its creation: one in
  `rebinding` catches up on every write since, and one in `verifying` rolls
  back if anything was written during its copy, and can be retried.
- While a migration is provisioning, copying, rebinding, verifying or
  rolling back, every promote of one of the tenant's objects holds the
  migration's row for its transaction (`FOR SHARE`). Promotes do not wait on
  each other; the migration's rebind waits for the promotes in flight.

## release/v0.5.0 — an upload presigned before a storage migration's rebind completes

- An upload records the bucket its URL is signed for. When a storage
  migration rebinds the collection between `UploadObject` and the PUT, the
  bytes land in that bucket, and `CompleteObject` now finds them there and
  moves them into the collection's new bucket before promoting the object.
  It used to answer `FAILED_PRECONDITION` ("object not uploaded yet"), and the
  object was discarded once its URL expired. The reconciler settles an
  upload left without a `CompleteObject` the same way.
- The object's `etag` is the one the collection's bucket reports for the
  moved copy, which can differ from the ETag the PUT returned. A
  `CompleteObject` that passes the PUT's ETag is still accepted.
- A disabled backend behind the bucket the URL named refuses the completion
  (`FAILED_PRECONDITION`, `ERROR_REASON_BACKEND_DISABLED`); a failed move
  answers `UNAVAILABLE`, and a retry repeats it.
- A migration's cleanup of the source bucket waits while an upload whose URL
  names it is still pending, at most until its URL expires and the
  reconciler settles it.

## release/v0.5.0 — batches ask the bucket gate again when they run

- The tag, restore and trash batches fail when their collection's backend was
  disabled after the batch was submitted, and write nothing. A permanent
  delete batch also fails on a draining backend or a bucket not ready for
  writes, where it used to fail each object on its own.
- A batch the gate refuses ends `FAILED` with the refusal's reason as its
  error code (`ERROR_REASON_BACKEND_DISABLED`, `ERROR_REASON_BACKEND_READ_ONLY`,
  `ERROR_REASON_BUCKET_PROVISIONING` or `ERROR_REASON_FAILED_PRECONDITION`),
  and the operation's error answers the refusal's own code
  (`FAILED_PRECONDITION` or `UNAVAILABLE`) rather than `UNKNOWN`. A batch copy
  refused at run time is answered the same way.
- The worker logs a refused batch at Warn and any other failed batch at Error
  (it was Warn); a batch cut short by the worker's shutdown stays at Warn.

## release/v0.5.0 — lifecycle expiry and the reconciler skip a disabled backend

- The lifecycle expiry no longer moves objects to the trash on a disabled
  backend, as `DeleteObject` to the trash is refused there. Its buckets are
  skipped each tick, logged at Warn with the gate's reason, and expire on the
  first tick after the backend is enabled. A draining backend still expires.
- The reconciler no longer HEADs, promotes or discards pending uploads on a
  disabled backend; they stay `PENDING`, and the overdue-pending gauge counts
  them, until it is enabled. Each tick logs the deferral at Warn.

## release/v0.5.0 — multipart sessions answer the bucket gate of their own bucket

- `CompleteMultipartUpload` and `PresignPart` ask the bucket gate about the
  bucket the upload was started in, where its parts are, rather than the
  collection's current binding. After a storage migration rebinds the
  collection, an upload started on the old backend is refused while that
  backend drains (`FAILED_PRECONDITION`, `ERROR_REASON_BACKEND_READ_ONLY`),
  and no longer refused because the new binding is provisioning or draining.
- `AbortMultipartUpload` and `ListParts` now ask the gate too, as reads: a
  disabled backend refuses them (`FAILED_PRECONDITION`,
  `ERROR_REASON_BACKEND_DISABLED`). A draining, provisioning or failed bucket
  still takes them; aborting an upload frees storage.
- A part URL's lifetime is bounded by the `max_presign_put_ttl` of the bucket
  the upload was started in.

## release/v0.5.0, sdk/python/v0.152.1, sdk/go/v0.152.1 — the SDK fakes refuse request text holding NUL

- `paladintest` (Go) and `paladin.testing` (Python) refuse a request any of
  whose strings holds a NUL character (U+0000) as `INVALID_ARGUMENT`, with the
  server's text: `key: holds a NUL character`, `metadata.value: holds a NUL
  character`. The refusal comes after authentication and before validation,
  as on the server, and no handler runs.
- A test that passed such text through either fake now fails as it would
  against the server.

## release/v0.5.0 — fixed texts for OAuth client refusals and unbuildable messages

- An RPC whose request or response message the server cannot build is
  `INTERNAL` with the message `the server cannot build this procedure's
  messages`. It used to carry the procedure's name and the type registry's own
  error. This is a build fault, unreachable with generated stubs; the cause is
  logged at Error.
- The `invalid_client` answers of `/oauth/token` and `/oauth/revoke` keep their
  `error_description` texts (`unknown client`, `client_secret required`,
  `invalid client_secret`), now fixed sentences rather than an error's text.
  The refusal's log line carries the cause in a `cause` field.

## release/v0.5.0 — the MCP presign tools bound `ttl_seconds`

- `paladin_presign_download`, `paladin_regenerate_upload_url` and
  `paladin_presign_part` refuse a `ttl_seconds` above 9223372036 as
  `invalid_argument: ttl_seconds: <value> is over the limit of 9223372036`,
  before the data plane is called. It used to wrap, and the plane refused a
  TTL the agent did not send.

## release/v0.5.0 — the session role answers a key set that will not load as 503

- `POST /session/refresh` answers `503` with `{"code":"unavailable"}` and the
  message `the keys that verify a bearer token could not be loaded; retry the
  call` when the keys that verify the session's refresh token cannot be
  loaded; it used to answer `204`. The session cookie is kept. A refresh
  token IAM refuses is still `401`.
- The console keeps the session on that answer, shows that sign-in is
  temporarily unavailable and checks again with backoff. An older console
  reads the `503` as signed out, so deploy the console with or before the
  session role.

## release/v0.5.0 — request text holding NUL is refused on every RPC

- Every RPC on the data, admin and IAM planes refuses a request whose
  strings hold a NUL character (U+0000) as `INVALID_ARGUMENT`, before any
  handler runs. The message names the field and never its value:
  `key: holds a NUL character`, `metadata.value: holds a NUL character`,
  `names[2]: holds a NUL character`. A map entry is named by its half —
  `tags.key` or `tags.value` — not by its key.
- Every string counts: singular and repeated fields, map keys and values,
  nested messages, oneofs and well-known types such as `StringValue` and
  `Struct` (user settings' `preferences`). `bytes` fields are not checked.
- Such text could not be stored: PostgreSQL holds no NUL in `text` and refuses
  `\u0000` in `jsonb`. A call carrying it could fail at the store and come
  back as `INTERNAL` — a `Login` whose subject held one did. Fields a handler
  already checked, such as an object key, keep their code but now answer
  with this message.
- The refusal comes after authentication: a call without valid credentials is
  still `UNAUTHENTICATED` first. `Login` takes no credentials, so a subject
  holding NUL is refused, and not recorded in the audit log.
- A client that sends such text deliberately should strip or replace it
  before the call; there is no flag to accept it.

## release/v0.5.0 — what a client is told about its own input

- A list RPC refuses a filter that does not compile with one line ending in
  `<line>:<column>: <message>`, in place of the CEL report that echoed the
  expression over several lines. In that message and in `CELService.Validate`'s
  `message`, a character that does not print is escaped (`\x7f`).
- A Cedar parse error, from `PolicyService.Validate` and from every write that
  carries a policy, names its line and column in the text that was sent; it
  used to count from the start of the built-in layer. A character in it that
  does not print is escaped.
- A policy that does not type-check is still one `PolicyService.Validate`
  warning, with its errors joined by semicolons on one line rather than by line
  breaks.
- `PolicyService.SimulateAuthz` answers a resource name it cannot read as
  `INVALID_ARGUMENT`, and a caller it refuses as `PERMISSION_DENIED` or
  `UNAUTHENTICATED`; every refusal used to be `INTERNAL`. The explanation
  quotes the resource name and ends in `allow` or `deny` rather than `1` or
  `0`.
- An amount in a currency that is no ISO 4217 code is refused in words
  (`unit_code "x": not an ISO 4217 currency code`), not as a dump of a Go
  value.
- An unknown timezone in user settings is refused as
  `unknown timezone "<name>"`, quoted, without the loader's own text.
- A capability `ttl_seconds` above 9223372036 is `INVALID_ARGUMENT`. It used to
  wrap: refused as a negative TTL, or minted with the default lifetime.
- `CreateCollection` (and the storage bootstrap's collections) refuse a name
  outside the collection grammar as `INVALID_ARGUMENT` before the insert,
  whose CHECK constraint refused it instead.
- A tenant display name longer than 255 characters is `INVALID_ARGUMENT` on
  create and update, refused before the insert rather than by its CHECK
  constraint.

## release/v0.5.0 — breaking: tenant policies can forbid capability delegation

- **`CapabilityService.Delegate` now asks Cedar `DelegateCapability`**, with
  the presented capability as the principal (`principal.kind ==
  "capability"`) and its own tenant as the resource, under
  `context.capability_op == "share"`. The built-in policy permits it in the
  capability's own tenant, so delegation works as before without a tenant
  policy. A tenant that wants to stop delegation can now `forbid` it, for
  example `forbid (principal, action == Action::"DelegateCapability", resource);`;
  `Delegate` then answers `PERMISSION_DENIED` ("denied by policy").
- **A forbid that already matches every capability now stops delegation
  too.** A tenant that followed the v40.2.0 note and forbids
  `principal.kind == "capability"` on every action could delegate until now;
  it cannot after this release. Narrow that `forbid` to the actions it means,
  or add `action != Action::"DelegateCapability"` to its condition.
- **`ListOperationGrants` reports `share` as `BUILTIN`** with the action
  `DelegateCapability`, instead of `CAVEATS_ONLY` with the `Delegate`
  procedure. No operation has the `CAVEATS_ONLY` basis any more; the enum
  value stays.

## release/v0.5.0, sdk/python/v0.151.5, sdk/go/v0.151.5 — a capability names a nested collection as one segment

- The resource a capability names an object by is
  `object://{tenant-id}/{collection segment}/{key}`: a nested collection's
  `/` is written `.`, as in the bucket path. Collection `invoices/2026` with
  key `r.pdf` is `object://{tenant-id}/invoices.2026/r.pdf`. Collections
  without a `/` keep their resources.
- A resource prefix on a collection now covers that collection's objects
  only. It used to cover every collection nested under it too, and a
  collection `a/b` with key `c` shared its resource with collection `a` and
  key `b/c`.
- `paladin.ObjectResource` (Go) and `paladin.object_resource` (Python) build
  the new form, and both SDKs' fakes match on it; `sdk/testdata/object_resources.json`
  holds the server and both SDKs to the same resources and coverage.
- Capabilities issued before this release keep their resources as written,
  and the server reads them in the new form. A resource that named a nested
  collection, such as `object://{tenant-id}/a/b/`, now covers the keys under
  `b/` of collection `a` and none of collection `a/b`'s objects: for a
  resource written in the old form, every object it reaches now it reached
  before. The exception is a resource with a `.` where the collection goes
  (`object://{tenant-id}/a.b/`): it matched no object before and now covers
  collection `a/b`. Revoke capabilities and delegations scoped to a nested
  collection, or holding such a resource, and issue them again with the SDK
  helpers; where the data is disposable, revoke them all.
- An SDK older than this release still builds the old form for a nested
  collection, which the server reads as described above. Upgrade the SDK
  with the server.

## release/v0.5.0 — the console checks an object key before sending it

- The console holds every key it sends to the object key rule first
  (`frontend/src/lib/objects/objectKey.ts`, tested against
  `sdk/testdata/object_keys.json`): the copy and move dialog and the bulk
  copy prefix name the problem beside the field and keep the confirm button
  disabled, and an upload whose folder and file name make a refused key
  fails in the upload list without a request.

## release/v0.5.0, sdk/python/v0.151.5, sdk/go/v0.151.5 — an object key is bounded in length and text

- An object key is at most 731 bytes of UTF-8, in segments of at most 255
  bytes, without control characters (Unicode category Cc: U+0000–U+001F,
  U+007F, U+0080–U+009F). `UploadObject`, `InitiateMultipartUpload` and
  `CopyObject` (`destination_key`) refuse any other key as
  `INVALID_ARGUMENT`, naming the rule and the reason with the limit. Such a
  key used to be accepted and then fail at the store, after the object's
  row was written.
- 731 is S3's 1024-byte path less the tenant id, the longest collection a
  name may be, and the two separators, so a key fits in every collection
  and stays valid wherever it is copied. 255 is the longest file name a
  filer-backed store (SeaweedFS) takes; it refuses a longer segment with
  `KeyTooLongError` whatever the path's length.
- `BatchCopyObjects` refuses a `destination_key_prefix` that leaves no room
  for a key: 731 bytes or more, a segment before its last `/` over 255
  bytes, or 255 bytes or more after it. A copy whose prefix and source key
  together break the rule fails that item, with the reason in the
  operation's failures.
- Objects stored before this release under a key that breaks only these
  rules stay readable and deletable, and storage ingest still promotes them:
  the storage path refuses only what would share another object's path or
  what the store cannot hold (over 1024 bytes, or not UTF-8). A copy of one
  needs a `destination_key` that keeps the rule.
- Both SDKs' fakes (`paladintest`, `paladin.testing`) refuse the same keys,
  held to the server by `max_key_bytes`, `max_segment_bytes` and the
  `lengths` cases of `sdk/testdata/object_keys.json`.

## release/v0.5.0 — every object has a storage path of its own

- A nested collection occupies one segment of the bucket path: its `/` is
  written `.`. Collection `invoices/2026/q1` stores key `report.pdf` at
  `<tenant>/invoices.2026.q1/report.pdf`, where it used to share
  `<tenant>/invoices/2026/q1/report.pdf` with key `2026/q1/report.pdf` of
  collection `invoices`. Collections without a `/` keep their layout.
  `Object.placement.storage_path` reports the new path.
- Objects of nested collections uploaded before this release are still
  listed, but their bytes are where the old layout put them, so reading them
  fails. Delete such objects and upload them again; on a cluster whose data
  is disposable, delete the nested collections and create them again. Their
  old bytes are not removed by Paladin, and they sit where the parent
  collection now keeps its own keys: an upload to the parent at such a key
  is refused by the store (`If-None-Match: *`) until they are removed from
  the bucket. The nested collections are
  `SELECT tenant_id, name FROM collections WHERE name LIKE '%/%'`.
- An object key is segments separated by `/`, none of them empty, `.` or
  `..`: no leading or trailing `/`, no `//`. `UploadObject`,
  `InitiateMultipartUpload` and `CopyObject` (`destination_key`) refuse any
  other key as `INVALID_ARGUMENT`, naming the rule and the reason. Such keys
  used to be stored as given while their storage path was normalised, so
  two objects of one tenant could share a path. A key ending in `/` is
  refused too: a filer-backed store keeps it as a directory and drops the
  bytes written to it.
- `BatchCopyObjects` refuses a `destination_key_prefix` with a leading `/`,
  or an empty, `.` or `..` segment before its last `/`, as
  `INVALID_ARGUMENT`. A copy whose prefix and source key together are not a
  canonical key fails that item, with the reason in the operation's
  failures.
- `CopyObject` without a `destination_key` keeps the source's key only if
  it is canonical; otherwise it is `INVALID_ARGUMENT`, and the copy needs a
  key of its own.
- `InitiateMultipartUpload` without a `key` names one, as `UploadObject`
  does. It used to store the object at the collection's own prefix.
- Both SDKs' fakes (`paladintest`, `paladin.testing`) refuse the same keys
  on `UploadObject` and `InitiateMultipartUpload`, held to the server by
  `sdk/testdata/object_keys.json`.
- Objects stored under a key that breaks the rule before this release stay
  listed, but reading their bytes fails, and their placement is not
  reported. Deleting them settles without deleting bytes, which may belong
  to the object whose key the old composer rewrote theirs to. Find them
  with:

  ```sql
  SELECT tenant_id, collection_id, id, path FROM objects
  WHERE path = '' OR path LIKE '/%' OR path LIKE '%/'
     OR path LIKE '%//%' OR path ~ '(^|/)\.\.?(/|$)'
  ```

  then delete each through the API, or, where the data is disposable,
  delete the rows.

## release/v0.5.0 — TenantBudgetService authorizes each call

`TenantBudgetService` now asks the policy engine on every call, under two new
Cedar actions on the `Tenant` resource: `ReadTenantBudget` and
`ManageTenantBudget`.

| RPC | Allowed to |
|-----|------------|
| `Get`, `ListReservations` | `platform.admin` for any tenant; `tenant.admin` for its own tenant |
| `Set` | `platform.admin` |
| `Summarize` | `platform.admin` |

- Any other caller is `PERMISSION_DENIED`, and a call with no principal is
  `UNAUTHENTICATED`. `bucket.admin`, `iam.admin`,
  `platform.tenant-provisioner` and `platform.capability-issuer` hold no
  budget grant.
- The tenant admin's read is a built-in permit, so it reaches every tenant
  whatever policy it was created with. A tenant policy can still `forbid`
  `ReadTenantBudget`.
- `Set` and `Summarize` need the `platform.admin` role in addition to the
  Cedar decision: the budget is a spend ceiling the platform sets, and
  `Summarize` reads every tenant's.
- A caller the gate refuses is answered before the capability subsystem's
  state, so `UNAVAILABLE` for a disabled subsystem now reaches only callers
  allowed the call.
- The console shows a tenant admin its tenant's budget and holds without the
  form to change them, and leaves the dashboard's budget alerts to platform
  admins.

## release/v0.5.0 — a tenant's audit trail holds only what was admitted to it

- An audit entry is filed in the trail of the tenant its resource names only
  when the call was admitted to that tenant: it is the caller's own, or the
  call's authorization admitted it there — a policy decision on that tenant,
  or a role that spans tenants. A call refused before that, and one that
  named a tenant it was never admitted to, is in the caller's trail alone,
  with `resource_name` recording the resource it named.
- `ListAuditLog` with a `tenant_id`, and its facet counts, no longer return
  entries of other tenants' callers that named a resource of that tenant.
- A call admitted to a tenant that then fails, a version conflict say, is
  still in that tenant's trail.
- Migration 112 applies the rule to existing entries: a refused entry filed
  under a tenant other than its actor's is taken out of that tenant's trail.

## release/v0.5.0 — inputs the server misread are refused

- A checksum must be its digest's one base64 spelling. A value with a line
  break, or with unused trailing bits set (`AAAAAB==` for `AAAAAA==`), is
  `INVALID_ARGUMENT` wherever a checksum is declared; it used to pass and
  then fail the comparison with the store's checksum.
- A canonical collection name whose backend or bucket holds a `/`
  (`storageBackends/a/b/buckets/…`) is `INVALID_ARGUMENT`. No backend or
  bucket can be addressed by such a name elsewhere in the API.
- A user settings name with anything after `/settings`
  (`users/{id}/settings/x`) is `INVALID_ARGUMENT`; it used to address
  `users/{id}`.
- `ListObjectVersions` with a malformed `page_token` is `INVALID_ARGUMENT`,
  as every other list is, not `INTERNAL`.
- A list filter whose evaluation costs more than the server's bound — nested
  comprehensions over literal lists, say — is `INVALID_ARGUMENT` on the list
  RPCs, matches nothing on `ListObjects`, and skips the row in subscriptions
  and lifecycle rules. Filters of ordinary shape stay orders of magnitude
  below it.
- A `trusted_proxies` entry written with an IPv6 zone (`fe80::1%eth0`) is
  refused when a role builds its listener, and the role does not start. Such
  an entry never trusted anything; write the address without its zone.

## release/v0.5.0 — the compose stack and the test suites run Postgres 19

`backend/deploy/docker-compose.yaml`, the e2e stack and the testcontainers
suites move from Postgres 18.7 to 19.0. A major cannot read the previous
major's data directory; the image keeps its data under
`/var/lib/postgresql/19/docker`, so an existing `paladin_pg_data` volume starts
empty under 19 with the 18 data left beside it. The local stack's data is
disposable, so drop the volume and let the stack recreate it:

```
docker compose -f backend/deploy/docker-compose.yaml down -v
```

A deployment on its own Postgres needs a major upgrade (`pg_upgrade`, or a
CloudNativePG major upgrade) before it runs against 19; Paladin's migrations
run unchanged on both majors.

## release/v0.5.0, sdk/python/v0.151.3, sdk/go/v0.151.3 — the Python fake's lease refusals speak as the server does

`paladin.testing`'s `Lease`, `GetLease` and `SettleLease` refuse with the
server's messages, which are limes's problem titles: `The capability holds no
lease`, `An ancestor of the capability holds a lease`, `Not found`, `The
access token is invalid` for a revoked capability, and `The request is
invalid: lease of no amount and no requests`. They used to be limes's own
error texts, such as `limes: lease not found`. Codes and `ErrorInfo` are
unchanged; a test matching the old text should match the limes code instead.

## release/v0.5.0 — refusals no longer name the package that wrote them

- A call with no principal is refused `UNAUTHENTICATED` with `no
  authenticated principal`, and one whose principal has no tenant with `the
  principal is not bound to a tenant`; both used to start with `auth: `.
- A delegated capability refused for its user starts `delegated capability
  refused`, and a user gone is `the user a delegated capability acts for is
  gone`, where both started with `auth: `.
- `BillingService` on a deployment without the capability subsystem answers
  `UNAVAILABLE` with `billing handler not wired`, where it was `billing:
  handler not wired`.
- A batch the server could not check for want of its own wiring is
  `INTERNAL`, `the batch could not be submitted: the server is at fault`,
  where it was `UNAVAILABLE`, `batch: bucket lookup not wired` or `batch:
  object lookup not wired`; no deployment is wired so.
- `DeleteOAuthClient` failing in the store is `INTERNAL`, `the OAuth client
  could not be deleted`, where the message was `delete oauth client: ` and the
  store's own error.

## release/v0.5.0 — the HTTP edges answer a key set that will not load with 503

- The MCP server's `/mcp`, `/sessions` and `/status` endpoints and the audit
  stream answer a bearer token whose signing key could not be fetched with
  `503 Service Unavailable` and the body `the keys that verify a bearer
  token could not be loaded; retry the call`, as the RPCs answer it
  `UNAVAILABLE`. They used to answer `401`, which told an OAuth client to
  re-authorize a token that may be good. The 503 carries no
  `WWW-Authenticate` challenge: retry the request instead.
- A token refused — expired, forged, another audience — is still `401` with
  the challenge it had.

## release/v0.5.0 — background deletes wait for a backend that takes writes

- The lifecycle hard delete and the purge drainer no longer delete bytes on a
  draining (read-only) or disabled backend, as `DeleteObject` with `permanent`
  is refused there. A trashed object past its retention stays in the trash,
  restorable, and a purge debt stays in `pending_purges`, unchanged, until
  the backend takes writes again; the first sweep after that removes them.
  Each sweep logs every bucket it defers at Warn, with the gate's reason.
- A tenant purged while its bytes sit on a draining backend keeps those bytes
  until the drain ends. A backend disabled for good rather than returned to
  service keeps its purge debts on record, and its buckets cannot be deleted
  while they are there.
- The multipart reaper and the abort drainer no longer abort uploads on a
  disabled backend; the sessions and abort debts stay until it is enabled
  again. A draining backend still takes the abort: parts were never an
  object, and aborting them frees storage.
- The reconciler no longer deletes the bytes of an upload that broke its
  registration on a draining or disabled backend; the object stays `PENDING`
  until the backend takes writes again, and each tick logs the deferral at
  Warn.

## release/v0.5.0 — a storage migration moves the trash with the tenant

- A shared→dedicated storage migration now copies, verifies and cleans up
  trashed objects as well as live ones, so `RestoreObject` works on an object
  trashed before the migration. It used to answer `FAILED_PRECONDITION` with
  `ERROR_REASON_OBJECT_BYTES_MISSING`, the bytes having stayed in the old
  bucket.
- `objects_total` and `objects_copied` on `GetTenantStorageMigration` count
  trashed objects too. A trashed object whose bytes were already gone from the
  bucket is counted as copied: there was nothing to move.
- A rollback copies back objects trashed after the rebind as well, so they
  stay restorable on the source bucket. They stay in the trash.

## release/v0.5.0, sdk/python/v0.151.2, sdk/go/v0.151.2 — lease and Delegate refusals name the presented capability

Codes and reasons are unchanged; only the message text moved. A client that
matches on the text should match on the code and the reason instead.

- `CapabilityService.Lease`, `GetLease` and `SettleLease`, refused for the
  capability they present, no longer begin with `capability:`:
  - `capability: a Biscuit copy cannot lease; …` is `the presented capability
    is a Biscuit copy, which cannot lease; present the capability it was
    attenuated from`;
  - `capability: leasing for a capability requires OpShare` is `the presented
    capability does not allow share, which leasing for a capability requires`;
  - `capability: a capability leases only for itself or …` is `the presented
    capability leases only for itself or a capability delegated from it`;
  - `capability: the store names no ancestors, …` is `the capability store
    names no ancestors, so a lease for another capability cannot be checked`.
- `CapabilityService.Delegate`:
  - `capability: delegation narrows a presented capability; send it in the
    X-Paladin-Capability header` loses its prefix;
  - `capability: parent_id must equal caller's own capability id` is
    `parent_id must be the id of the presented capability`;
  - `capability: a Biscuit copy cannot delegate; attenuate it instead` is `the
    presented capability is a Biscuit copy, which cannot delegate; attenuate
    it instead`.
- Both SDKs' fakes (`paladintest`, `paladin.testing`) answer with the same
  texts. Their Delegate from a parent without `share` now answers as the
  server does — `PERMISSION_DENIED`, `The token does not allow this request`,
  with reason `ERROR_REASON_CAPABILITY_OP_NOT_ALLOWED` and limes code
  `op_not_allowed` — where it said `capability: caller lacks OpShare`, and
  checks `parent_id` and a Biscuit copy before `share`, in the server's order.

## release/v0.5.0 — a key set that will not load is answered Unavailable

- A bearer or refresh token whose signing key the server must fetch, from an
  identity provider that does not answer, is answered `UNAVAILABLE` rather
  than `UNAUTHENTICATED`: the server could not decide, and the token may be
  good. The message is `the keys that verify a bearer token could not be
  loaded; retry the call` (`… a refresh token …` on the IAM plane's refresh),
  where it was `bearer token could not be verified`. Both SDKs already retry
  `UNAVAILABLE`; a client that treated this answer as a bad token and asked
  for a new one should retry instead.
- A token signed by a key the identity provider does not publish, after a
  fetch that succeeded, is still `UNAUTHENTICATED`, `bearer token signed by
  an unknown key`.

## release/v0.5.0, sdk/python/v0.151.1, sdk/go/v0.151.1 — a refused bearer token is answered without the JWT library's words

Codes are unchanged; only the message text moved. A client that matches on
the text should match on the code and, for a capability, the reason instead.

- A bearer token the planes or the IAM plane refuse is answered with the
  reason alone. `jwt: malformed token: jws.ParseString: failed to parse
  string: …` is `malformed bearer token`; `jwt: token expired: …` is `bearer
  token expired`, and likewise `bearer token not yet valid`, `bearer token
  issuer mismatch`, `bearer token audience mismatch`, `bearer token signature
  invalid`, `bearer token signed by an unknown key` and `bearer token claims
  invalid`. Any other failure to verify one, such as a key set that would not
  load, is `bearer token could not be verified`. The library's text stays in
  the server's log.
- `AuthService.RefreshToken` and `ExchangeAudience` refuse a refresh token
  the same way, naming it: `refresh token: jwt: malformed token: …` is
  `malformed refresh token`, and likewise `refresh token expired`, `refresh
  token audience mismatch` (`refresh token: wrong audience` before) and
  `refresh token claims invalid` (a token without `refresh: true`, a jti or a
  user_id).
- `paladintest` and `paladin.testing` under strict auth answer a bearer token
  they did not issue `malformed bearer token`, and a revoked one `bearer token
  expired`.
- Both fakes answer a revoked capability as the server does: `The access
  token is invalid`, with reason `CAPABILITY_REVOKED` and limes code
  `revoked`, rather than `capability: revoked` with no reason. `paladintest`
  answers a capability it does not know the same way with reason
  `CAPABILITY_INVALID_TOKEN`, rather than `capability: invalid signature`.

## release/v0.5.0 — `UNAVAILABLE` answers no longer quote the backend that failed

The code is unchanged; the message is a fixed sentence and the backend's own
error is in the server's RPC log line.

- Completing an upload, or restoring an object, when the storage backend could
  not be asked: `the uploaded bytes could not be checked; retry` and `the
  object's bytes could not be checked; retry`, instead of the S3 client's
  error with its URL and request id.
- Creating or adopting a bucket when the backend could not say whether it
  exists: `the backend could not be asked whether the bucket exists; retry`.
- `PlatformStatsTenants` when the worker did not answer: `the worker's census
  could not be read; retry`.
- A capability whose taint lookup, or whose delegating user's lookup, failed:
  `the capability could not be checked; retry`, as other capability outages
  already read.

## release/v0.5.0 — `GetBridgeStatus` answers a verdict, not a transport error

When no MCP replica answered, `error` is one of `the MCP server is
unreachable`, `the MCP server timed out`, `the MCP server answered HTTP <n>` or
`the MCP server's answer could not be read`. It used to be the HTTP client's
error, naming the replica's URL. The full error is in the admin plane's
`mcp bridge unreachable` log line.

Each upstream's `error` is a verdict too: `the plane is unreachable`, `the
plane timed out`, `the plane's certificate was refused`, `the TLS handshake
with the plane failed` (the plane ended it, as when it refuses the MCP
server's client certificate) or `the plane answered HTTP <n>`. It used to be
the MCP server's own probe error. The full error, x509 detail included, is in
the MCP server's `mcp upstream probe failed` log line. The console names the
verdict on the unreachable plane's badge.

## release/v0.5.0 — refused deletes name resources, not tables

Codes and reasons are unchanged; the message text moved. The table and the
constraint behind each refusal are in the server's RPC log line instead.

- `PurgeTenant` refused by what the tenant still owns reads `tenant still owns
  resources; remove them before purging it: held by users` (or `collections`,
  `owned buckets`, `billing charges`, …). It used to name the table, as in
  `tenant still has rows referencing it; …: users`.
- `DeleteBucket` names what holds the bucket the same way:
  `… referenced by 1 tenant default bindings` rather than
  `1 tenant_default_bindings`.
- A storage migration's recorded error, which `GetTenantStorageMigration`
  returns, no longer carries the database's or the storage backend's error. A
  refused rebind reads `rebind refused: collection "photos" cannot move to the
  dedicated bucket`; a failed physical verify names the object and the problem,
  as in `physical verify: docs/a.txt missing in the target bucket`.
- A purge refused by a legal hold or a retention window still names the object
  version holding it, as before.

## release/v0.5.0, sdk/python/v0.151.0, sdk/go/v0.151.0 — refusal messages no longer begin with a package name

Codes and `ErrorInfo` reasons are unchanged; only the message text moved. A
client that matches on the text should match on the reason instead.

- API tokens: `api_token: token not found` is `API token not found`, and the
  same for `malformed API token`, `API token expired`, `API token revoked`,
  `API token audience mismatch`, `invalid API token request` and the rate-limit
  refusals (`API token rate limit …`). The Go and Python SDK fakes answer the
  same.
- IAM: `auth/store: resource_version mismatch` is `resource_version mismatch`,
  and `auth/store: subject already exists in tenant` is `subject already exists
  in tenant`; `invalid page_token` and `resource not found` likewise.
- A batch's per-object reason `statemachine: version conflict` is `object
  version conflict`, and `statemachine: object not found or wrong state` is
  `object not found or not in the expected state`.
- `cedar: stored policy does not compile` is `stored policy does not compile`.

## release/v0.5.0 — every write answers the backend's and bucket's state alike

- A bucket still provisioning on its backend now refuses a write with
  `UNAVAILABLE` and the new reason `ERROR_REASON_BUCKET_PROVISIONING`, not
  `FAILED_PRECONDITION`: the reconciler creates the bucket on its own, so a
  retry helps. A bucket that failed to provision, or is being deleted, refuses
  a write with `FAILED_PRECONDITION` (`storage bucket is not ready for
  writes`).
- A draining (read-only) or disabled backend's refusal now carries its
  reason, `ERROR_REASON_BACKEND_READ_ONLY` or `ERROR_REASON_BACKEND_DISABLED`,
  in the error's `ErrorInfo`. It came with the code alone before.
- `RestoreObjectVersion` and `CompleteObject` — its already-completed no-op
  included — used to proceed on a draining or provisioning backend. They are
  now refused there like every other write of bytes.
- A write that changes only Paladin's rows and leaves the backend's bytes as
  they are goes through on a draining backend and on a bucket that is
  provisioning, failed or being deleted; a disabled backend refuses it with
  `ERROR_REASON_BACKEND_DISABLED`. These are `UpdateObject` (and the tag RPCs
  on it), `DeleteObject` to the trash, `RestoreObject`,
  `SetObjectRetention` and `SetObjectLegalHold`. The last two used to be
  refused while the backend drained.
- `SetObjectTaint`, setting or clearing, is answered by no backend or bucket
  state: it goes through on a draining, disabled or provisioning backend,
  decided by Cedar alone. A taint keeps content from capabilities, so it must
  be settable while the backend still serves that content. It is still
  refused with `INTERNAL` when the bucket cannot be looked up.
- A write whose bucket could not be looked up is refused with `INTERNAL`
  rather than authorized without its bucket and carried out.
- `GetObjectLock` is a read: a draining backend now serves it instead of
  refusing it with `FAILED_PRECONDITION`.
- `CompleteMultipartUpload` and part URLs (`PresignPart`) for a session opened
  before its backend began draining used to go through; they are now refused
  like every other write. `AbortMultipartUpload` is unchanged.
- The batch delete, tag, restore and copy submits answer the same states the
  single-object writes do, before anything is queued: a batch delete to the
  trash, a tag batch and a restore batch go through on a draining backend, a
  permanent batch delete does not, and a copy may still read from a draining
  source.

## release/v0.5.0 — a store failing behind a lookup is INTERNAL, not NOT_FOUND

- `GetTenant`, `PurgeTenant`, `PreviewPurgeTenant`, `GetTenantStorageMigration`
  and `MigrateTenantStorageLayout` answer `NOT_FOUND` only for a tenant that is
  not there, with the message `tenant not found`; `GetTenantStorageMigration`
  for a tenant with no migration says `no storage migration for this tenant`,
  still `NOT_FOUND`. A database
  that could not be read is `INTERNAL`, with a request id; it used to be
  `NOT_FOUND`, carrying the driver's error as its message.
- `MigrateTenantStorageLayout` answers `FAILED_PRECONDITION` for a tenant with
  no private collections, or with them in more than one bucket, as before; a
  database that could not say which bucket is `INTERNAL`, not
  `FAILED_PRECONDITION`.
- The same holds for the IAM calls that load a user first: `WhoAmI`,
  `ListMyMemberships`, `SwitchTenant`, `ChangePassword`, and the admin user
  calls (`UpdateUser`, `DeleteUser`, `GrantScopes`, `RevokeScopes`,
  `ResetPassword`, …). A user that is not there is `NOT_FOUND` with the message
  `user not found` (it was `auth/store: not found`); a store that failed is
  `INTERNAL`.

## release/v0.5.0 — version reads that would answer wrongly fail instead

- `GetObjectVersion` whose current-version pointer cannot be read answers
  `INTERNAL`, where it answered the version with `is_current: false`.
- `RestoreObject` on a versioned collection whose versioning config or
  current version cannot be read answers `INTERNAL`, where it restored the
  object and left its current version on the delete marker.

## release/v0.5.0 — completing a multipart upload whose object moved on is refused

- `CompleteMultipartUpload` for an upload whose object is no longer PENDING
  went on to assemble the parts. It now answers `FAILED_PRECONDITION`
  unless the object is AVAILABLE with this completion's checksum: a retry
  of a completion whose object was already promoted is not refused.

## release/v0.5.0 — a default binding for a missing tenant answers NOT_FOUND

- `SetTenantDefaultBinding` naming a tenant id that does not exist answered
  `PERMISSION_DENIED` (`ERROR_REASON_BUCKET_NOT_GRANTED`), or
  `INVALID_ARGUMENT` when the bucket was missing too. It now answers
  `NOT_FOUND` for the tenant, as the slug form of the name already did.

## release/v0.5.0 — a batch tag update refuses an object that is not AVAILABLE

- `BatchUpdateTags` reported an object in the trash or still uploading as
  `resource_version mismatch`, after trying it three times. Its failure now
  says `failed_precondition: object state <STATE> takes no metadata update`,
  the reason `UpdateObject` gives, and the object is tried once.

## release/v0.5.0 — every paladin.object.purged names the backend as `backend_id`

- A `paladin.object.purged` event from a lifecycle hard delete (`source:
  lifecycle`) carried the storage backend under `backend`; it now carries it
  under `backend_id`, as a permanent delete's and the purge drainer's always
  did. A subscriber reading `backend` on lifecycle purges reads `backend_id`.

## release/v0.5.0 — ListAuditLog answers a failing store as INTERNAL

- `ListAuditLog` answers `INTERNAL` when the store fails; it used to answer
  `UNKNOWN`. A page token the store cannot resume is still
  `INVALID_ARGUMENT`.

## release/v0.5.0 — UserService tells a failing store from a missing user

- Every `UserService` RPC that reads a user first (`UpdateUser`,
  `DeleteUser`, `GrantScopes`, `RevokeScopes`, `ResetPassword`,
  `ListOAuthGrants`, `RevokeOAuthGrant`, `ListUserCapabilities`) answers
  `INTERNAL` when the store fails. It used to answer `NOT_FOUND`, as if the
  user were gone.
- `GrantScopes` and `RevokeScopes` answer `NOT_FOUND` for a user removed
  meanwhile and `ABORTED` for one changed meanwhile, instead of `INTERNAL`.
- `ResetPassword` on a user removed meanwhile answers `NOT_FOUND` instead of
  `INTERNAL`.
- `ListUsers` answers `INVALID_ARGUMENT` for a `page_token` it did not mint
  and `INTERNAL` for a failing store; both used to answer `UNKNOWN`.
- `CreateUser` and `ResetPassword` answer `INTERNAL` when the password cannot
  be hashed for a reason other than its length; a password longer than 72
  bytes is still `INVALID_ARGUMENT`.

## release/v0.5.0 — writing a user that is not there is NOT_FOUND

- `UpdateUser` and `DeleteUser` on a user removed after it was read now
  answer `NOT_FOUND` with `ERROR_REASON_NOT_FOUND`. They used to answer
  `ABORTED` with `ERROR_REASON_VERSION_CONFLICT`. `ABORTED` is still the
  answer for a stale `resource_version`.

## release/v0.5.0 — writing an event subscription that is not there is NOT_FOUND

- `UpdateEventSubscription` and `DeleteEventSubscription` on a subscription
  removed after it was read now answer `NOT_FOUND` with
  `ERROR_REASON_NOT_FOUND`. They used to answer `ABORTED` with
  `ERROR_REASON_VERSION_CONFLICT`, which told a client to re-read and retry
  what can never succeed. `ABORTED` is still the answer for a stale
  `resource_version`.
- `ListEventSubscriptions` answers `INTERNAL` when the store fails; it used
  to answer `UNKNOWN`.

## release/v0.5.0 — object and multipart store failures are no longer the caller's fault

- `CompleteMultipartUpload`, `AbortMultipartUpload`, `PresignPart` and
  `ListParts` answered `NOT_FOUND` whenever the upload session could not be
  read, an unavailable database included. Only an upload that is not there is
  `NOT_FOUND` now; a store failure is `INTERNAL` and worth retrying.
- `PresignPart` answers a presigner failure with `INTERNAL`; it had no code.
- `LookupObject` answers a store failure with `INTERNAL`, not `NOT_FOUND`.
- `CompleteObject` answers a storage backend it could not reach with
  `UNAVAILABLE`; `FAILED_PRECONDITION` is kept for nothing uploaded yet.

## release/v0.5.0 — TestBackend answers a store failure as INTERNAL

- `TestBackend` answers `INTERNAL` when the backend cannot be read; it
  answered `NOT_FOUND` for any failure, so a database outage read as a
  backend that does not exist. A backend that is not registered is still
  `NOT_FOUND`.

## release/v0.5.0 — a collection RPC the store fails answers INTERNAL

- `BindCollectionToBucket` to a bucket that is not registered answers
  `NOT_FOUND` (`ERROR_REASON_BUCKET_NOT_FOUND`), as `CreateCollection` does,
  and a store failure `INTERNAL`; both answered `FAILED_PRECONDITION`. A
  platform admin's rebind of another tenant's collection now applies.
- `GetCollection` answers a store failure `INTERNAL`, not `NOT_FOUND`;
  `ListCollections` answers it `INTERNAL`, not `UNKNOWN`.
- `EnsureTenantStorage` answers a collection whose bucket was deleted under
  it `NOT_FOUND`, not `INTERNAL`.

## release/v0.5.0 — a bucket RPC the store fails answers INTERNAL

- `ListBuckets` and `ListAccessibleBuckets` answer a store failure as
  `INTERNAL`; they used to return it with no code, which clients saw as
  `UNKNOWN`.
- `SetBucketPolicy`, `SetLifecycleRules`, `SetObjectLock`, `SetVersioning`
  and `SetReplication` answer `INTERNAL` when the bucket cannot be read back
  after the write. They used to answer success with an empty bucket.

## release/v0.5.0 — updating an object that is not AVAILABLE is FAILED_PRECONDITION

- `UpdateObject`, and the `PutObjectTags` / `DeleteObjectTags` calls built on
  it, on an object in the trash or still uploading now answer
  `FAILED_PRECONDITION`, as `DeleteObject` already does. They used to answer
  `ABORTED` with `ERROR_REASON_VERSION_CONFLICT`, which told a client to
  re-read and retry an update that could never land. `ABORTED` is still the
  answer for a stale `resource_version` on an AVAILABLE object.

## release/v0.5.0 — updating a tenant that is not there is NOT_FOUND

- `UpdateTenant` on a tenant that does not exist now answers `NOT_FOUND` with
  `ERROR_REASON_NOT_FOUND`, as `GetTenant` does. It used to answer
  `ABORTED` with `ERROR_REASON_VERSION_CONFLICT`, which told a client to
  re-read and retry. `ABORTED` is still the answer for a stale
  `resource_version`, and a tenant in the trash still answers
  `FAILED_PRECONDITION`.

## release/v0.5.0 — writing to a collection that is not there is NOT_FOUND

- `UpdateCollection`, `DeleteCollection` and `BindCollectionToBucket` on a
  collection the tenant does not have now answer `NOT_FOUND`, as
  `GetCollection` does. They used to answer `ABORTED` with
  `ERROR_REASON_VERSION_CONFLICT`, which told a client to re-read and retry.
  `ABORTED` is still the answer for a stale `resource_version`.

## release/v0.5.0 — a billing summary says when the tenant's budget cannot be read

- `GetTenantSummaryResponse.budget_ceiling` has a new arm,
  `budget_unreadable` (an empty `BudgetUnreadable` message): the tenant budget
  store could not be read, so whether the tenant has a cap is unknown. The
  spend, refunds, charge count and top lists are still the ledger's, and
  `GetTenantSummary` answers them rather than failing. Before, it answered such
  a summary with no budget ceiling, which reads as a tenant with no cap
  configured. A tenant with no budget still gets a summary with no arm set.
- A client that branches on `budget_ceiling` should handle the new arm. A
  client built from stubs older than this release sees it as an unset oneof —
  no budget — so regenerate before relying on the distinction.
- A ledger that cannot be read still fails the summary, as before.
  `GetTenantTimeSeries`, which reads the budget only for a unit to fall back
  on, is unchanged: it logs the failure and answers in the platform's
  currency.

## release/v0.5.0 — updating or deleting a backend that is not there is NOT_FOUND

- `UpdateBackend` and `DeleteBackend` on a storage backend that is not
  registered now answer `NOT_FOUND`, as `GetBackend` does. They used to answer
  `ABORTED` with `ERROR_REASON_VERSION_CONFLICT`, which told a client to re-read
  and retry. `ABORTED` is still the answer for a stale `resource_version`.

## release/v0.5.0 — a quota for a tenant or bucket that is not there is NOT_FOUND

- `SetQuota` for a tenant, or a backend and bucket, that does not exist now
  answers `NOT_FOUND`. It used to answer `INTERNAL` with the database's
  constraint error as its message. A client that retried an `INTERNAL` here
  should stop and check the tenant or bucket it names.

## release/v0.5.0 — cancelling an operation that is not there is NOT_FOUND

- `CancelOperation` on an operation the tenant does not have now answers
  `NOT_FOUND`, as `GetOperation` does. It used to answer
  `FAILED_PRECONDITION`, which is still the answer for an operation that has
  already finished. A client that treated `FAILED_PRECONDITION` as "gone"
  should handle `NOT_FOUND` too.

## release/v0.4.0 — a purged tenant's slug can be released after a period

- **`admin.tenants.slug_reservation_period`** (optional): how long a purged
  tenant's slug stays reserved. Set, the worker releases each slug once that
  long has passed since its purge and logs it. Unset — the default — keeps
  every slug until an operator releases it, as before. It must be positive and
  no shorter than `auth.access_token_ttl` and `auth.scoped_token_max_ttl`, or
  the pods refuse to start.
- **A slug purged again after reuse is retired anew.** With
  `admin.tenants.reserve_slugs: false`, a slug taken again and purged again
  now records the tenant purged last and that purge's time; it used to keep
  the first tenant and the first purge.

## release/v0.4.0, sdk/python/v0.148.0, sdk/go/v0.148.0 — retired tenant slugs can be listed and released

- **`TenantService.ListRetiredTenantSlugs` and `ReleaseTenantSlug`**: list the
  slugs purged tenants held, and forget one so a new tenant can take it.
  Platform admins only. Additive.
- **`SLUG_TAKEN` errors carry ErrorInfo metadata `holder`**: `live`,
  `trashed` or `retired`. Additive.

## release/v0.4.0 — a tenant's slug stays reserved after trash and purge

- **Creating a tenant refuses a slug a trashed tenant holds, or a purged
  tenant held**, with `AlreadyExists` and reason `SLUG_TAKEN`. Before, a
  trashed tenant's slug was free to take, and restoring the trashed tenant
  then failed. Set `admin.tenants.reserve_slugs: false` to keep the old
  behaviour and allow reuse after purge.
- **A purge records the slug in the new `retired_tenant_slugs` table**,
  whatever the setting. Slugs purged before this release were not recorded
  and stay free.
- **The slug can no longer be updated in the database, not even with
  `paladin.allow_slug_rename`**; the trigger ignores that setting now.

## release/v0.4.0, sdk/python/v0.147.0, sdk/go/v0.147.0 — a tenant's slug never changes

- `TenantService.RenameTenantSlug` and `TenantService.ResolveRenamedSlug` are
  removed, from the API and from both SDKs. A slug is set when the tenant is
  created and never changes: Cedar names the tenant by it, and so do tokens,
  policies and every `tenants/<slug>` a client holds, so a rename left all of
  them pointing at a name that no longer existed. Change what people see
  through `display_name` instead.
- Migration `109` drops `tenant_slug_history`, which recorded the renames and
  is no longer read.
- A tenant restored from the trash whose slug another tenant took meanwhile
  can no longer be renamed out of the way: purge the other tenant first.

## release/v0.4.0 — the console chart drops `config` and `metadata`

- The console chart no longer takes `config` or `metadata`, and renders no
  `paladin-console-config` ConfigMap. Nothing read either since the console
  became a static export: the build metadata it shows is baked in at build
  time from the image's build args. The schema refuses unknown keys, so an
  overlay that still sets `config` or `metadata` fails to render: drop them.
- An overlay that replaced `volumes` or `volumeMounts` and kept the `config`
  volume must drop it too: it names the ConfigMap that is no longer rendered.

## release/v0.4.0 — roles wait for Postgres at start

- A role that finds Postgres down at start retries, logging each refusal,
  for `datastores.postgres.timeouts.startup_wait` (90s by default) before it
  exits, where it exited at once. Once the database is back, roles start
  within seconds instead of after the kubelet's restart delay.
- Keep `startup_wait` inside the startup probe's window
  (`initialDelaySeconds + periodSeconds × failureThreshold`, 125s by
  default); `0` restores the single attempt.

## release/v0.3.0 — the capability signing key can be rotated

- `capability.previous_public_keys` lists keys rotated out of signing, each a
  PKIX PEM public key at `path` with an optional `kid`. The planes keep
  verifying the capabilities they signed, and the capability JWKS keeps
  publishing them; nothing signs with them. Empty by default, so nothing
  changes until it is set.
- The chart mounts the Secret keys named in
  `capabilitySigningKeySecret.previousKeys` beside the signing key.
- The procedure is in
  [the rotation runbook](../runbooks/capability-signing-key-rotation.md).

## release/v0.3.0, sdk/python/v0.146.3, sdk/go/v0.146.3 — limes v1.0.0-rc.73: a bumps table in the limes schema

- pgstore migration 044 adds `limes.bumps`. The `migrate` hook applies it
  before the new pods serve; a pod of this release refuses to start against
  a limes schema still at version 43.
- A refusal is answered with the problem type, status and challenge of the
  limes code it names, where an error carrying one refusal's code inside
  another's family took the family's.
- No configuration keys change.

## release/v0.3.0, sdk/python/v0.146.3, sdk/go/v0.146.3 — limes v1.0.0-rc.71: refusal codes and stricter token-endpoint input

- A capability whose upstream names no revocation lineage (limes code
  `no_revocation_lineage`) is answered `INTERNAL`, where it was
  `UNAVAILABLE`: it is a configuration to fix, and a client that retried on
  `UNAVAILABLE` should not retry it.
- The MCP token endpoint (`/oauth/token`) reads `scope` as RFC 6749 §3.3
  writes it: printable ASCII tokens separated by single spaces. A tab, a
  line break, a quote, a backslash or a non-ASCII byte in it is refused
  with `invalid_scope` (400), where it was split on any whitespace.
- Introspection answers `active: false` for a token of an audience the
  asking client does not serve, before its revocation is looked up; it
  could answer `server_error` when the revocation store failed.
- The key set the exchange fetches for subject tokens is capped at 1 MiB; a
  larger document leaves the keys unavailable until a smaller one is served.
- No migrations, and no configuration keys change.

## release/v0.3.0 — the console ships as a static export behind a Go server

- The console image runs no Node: a Go server serves the static export and
  the routes it needs (ADR-0049). The chart's values keep their names; the
  default `resources` drop to 50m/64Mi requested and 1000m/128Mi limit, and
  the `next-cache` volume is gone.
- With `backend.tls`, the relay trusts the backend's CA through
  `PALADIN_BACKEND_CA_FILE`, which the chart sets; `NODE_EXTRA_CA_CERTS` is no
  longer set. An overlay that put `NODE_TLS_REJECT_UNAUTHORIZED` or
  `NODE_OPTIONS` in `extraEnv` can drop them: nothing reads them.
- `PALADIN_BFF_MAX_CONNECTIONS` is gone; the relay carries one form at a time.
- The image's healthcheck is `paladin-console probe`; a compose file that
  checked the console with `wget` must use it, since the image has no shell.

## release/v0.3.0 — migrate and bootstrap wait for the database

- `paladin migrate` and `paladin bootstrap` retry an unreachable database for
  up to 2 minutes before they fail, instead of failing on the first refused
  connection. Each attempt that fails is logged at WARN with its cause.
- The chart's `jobs.bootstrap.activeDeadlineSeconds` default rises from 120
  to 180, so the Job outlasts that wait. A deadline set below about 180
  seconds, for either Job, cuts the wait short.

## release/v0.3.0, sdk/python/v0.146.2, sdk/go/v0.146.2 — Login refuses an upstream code

- `AuthService.Login` answers `INVALID_ARGUMENT` when `upstream_code` is set.
  It used to be accepted and ignored: no upstream IdP signs anyone in to
  Paladin. The field is deprecated in the proto; leave it unset.
- The console's login page no longer reads `?upstream_code=` from its URL.

## release/v0.3.0 — the console chart drops what its BFF read

- The console chart no longer takes `healthSnapshotTokenSecret`,
  `backend.healthRoles`, or `backend.urls` other than `iam`; an overlay still
  setting any of them fails schema validation. Remove them: the console's
  server reaches only the iam plane now, for the OAuth consent relay
  (ADR-0048).
- The console's NetworkPolicy reaches the iam pods alone, on the iam port, and
  only the backend chart's iam role admits the console's pods.
- `session.service.name` defaults to the backend release's session Service,
  `<fullname>-session`, built like the iam URL from `backend.release`.
- `values-prod.yaml` drops `service.stickySessions`: nothing needs a browser
  pinned to one console replica since the session moved to the session role.

## release/v0.3.0 — the console calls the planes through the session role

- The console holds no token now (ADR-0048). The browser calls the session
  role at `/session/` on the console's own host, with the session cookie
  `__Host-paladin_session` and nothing else; the role attaches each plane's
  access token. Everyone signs in again once: the old cookie, `paladin_rt_iam`,
  is no longer read.
- The backend chart runs `deployments.session` by default, and the console
  chart routes `/session/` to `paladin-core-session`. Set
  `session.service.name` in the console chart if the backend release is named
  otherwise. The console and `/session/` must share a host, as the charts'
  ingress makes them; `config.session.console_origins` is optional and names
  further origins the console is served from.
- A state-changing call must carry an `Origin` naming that host. The session
  role trusts `X-Forwarded-Host` from the ingress for it.
- The console's `/api/auth/*`, `/api/rpc/*`, `/api/shell` and
  `/api/audit/stream` routes are gone; `/api/banner` serves the operator's
  banner. Its server now reads only `PALADIN_IAM_URL`, for the OAuth consent
  relay.
- Compose runs a Caddy front, `paladin-front`, on `localhost:3002`: it serves
  the console and routes `/session/*` to `paladin-session`, as the ingress
  does on a cluster.

## release/v0.3.0 — the charts can run the console's session role

- The backend chart adds `deployments.session` (`serve session`, ADR-0048),
  off by default. Enabling it requires `config.session.console_origins`, the
  console's origin; the chart refuses to render without one. Its NetworkPolicy
  reaches the api, iam and admin roles and no database, and those roles admit
  it.
- The console chart adds `session.service.name` and `session.service.port`:
  once the name is set, its IngressRoute and Ingress send `session.pathPrefix`
  (`/session/`) to that Service on the console's own hosts. Point it at
  `<backend release>-session`.
- Nothing calls the role yet: the console still signs in through its own
  server.

## release/v0.3.0 — the console's session role

- `paladin serve session` is a new role (ADR-0048): it will hold the console's
  session cookie and the tokens behind it, and forward the console's calls to
  the planes. It has no database and no key; it mints each plane's token at the
  iam plane and verifies refresh tokens by `auth.jwks_url`. Nothing routes to
  it yet: the console still signs in through its own server.
- New config block `session`: `server` (`:8086`), `console_origins`,
  `upstreams` (the planes, as `mcp.upstreams` names them) and `rotate_after`
  (default `5m`). The chart's values carry it; it takes effect once a release
  deploys the role.
- Compose runs a `paladin-session` container on `:8086`.

## release/v0.3.0 — platform health is read by the admin role

- The console's health page calls the admin plane's
  `SystemService.GetPlatformHealth`. The admin role reads every role's
  `/system/health.json` with `runtime.health_snapshot_token`, which it already
  holds, and lists a role it cannot read as unhealthy with the reason.
- New config: `admin.health.roles` (name and URL per role), `admin.health.timeout`
  (default `5s`) and `admin.health.ca_path`. The chart fills the roles from the
  enabled deployments, at `https` with the internal CA when `internalTLS` is on;
  set them yourself only outside the chart.
- The chart's NetworkPolicies let the admin role reach every role's health
  listener, its own included.
- The console's `/api/health/all` route is gone, and the console no longer reads
  the health token. Its chart value `healthSnapshotTokenSecret` is still
  accepted and still mounted, unused; it is removed in a later release.

## release/v0.3.0 — the IAM plane runs as its own role

- `paladin serve iam` serves the IAM listener (`:8085`): login and the token
  RPCs, users, the OAuth authorization server and the session JWKS. It is the
  one role that loads `auth.session_key_path` (ADR-0047). `serve api` now
  serves the data plane alone and verifies sessions by `auth.jwks_url`, so it
  needs that URL and no longer opens `:8085`.
- The chart adds `deployments.iam` with its own Service, NetworkPolicy and
  Role; `auth.sessionKey.roles` defaults to `[iam]`, and `config.auth.jwks_url`
  and `config.mcp.upstreams.iam_url` point at `<release>-iam:8085`. The
  IngressRoute and Ingress send the IAM procedures, `/oauth/`, the AS metadata
  and `/.well-known/jwks.json` to it. Anything dialling `<release>-api:8085`
  must dial `<release>-iam:8085` instead; the console chart does so itself.
- With `internalTLS` on, the certificate's SANs must also name
  `<release>-iam`, or every role's JWKS fetch fails its TLS check.
- Overrides set under `deployments.api` for probes, resources or replicas are
  not inherited: set them under `deployments.iam` as well.
- The OAuth AS metadata's `jwks_uri` is derived from its issuer;
  `mcp.oauth.authorization_server.jwks_uri` is removed from the config, and a
  config still setting it is refused at load.
- `auth.signingKey`, accepted unused since sessions became ES256, is removed
  from the chart, and an overlay still setting it fails schema validation.
- Compose runs a `paladin-iam` container; the console's health page lists
  `iam` beside `api` (add `iam` to `backend.healthRoles` if you set it).

## release/v0.3.0 — each role's service account reads only its own Secrets

- The chart renders one Role per role, `<release>-secret-reader-<role>`,
  naming the Secrets that role's config makes it read (ADR-0047), in place of
  the shared `<release>-secret-reader`. A role that reads none gets no Role.
- `rbac.secretReader.secretNames` is now granted to every role on top of its
  own; every config ref is derived, so drop entries that only repeated one.
- Secrets named by data — a registered storage backend's
  `credentials_secret_ref`, an event sink's `k8s:` refs — must live in
  `config.runtime_secrets.namespace`, which you create; the admin plane, the
  dispatcher and bootstrap may read any Secret there, and a ref naming another
  namespace is refused. Left empty, no such Secret is readable.
- The shared `<release>-secret-reader` Role and RoleBinding are Helm hooks,
  which neither Helm nor Argo CD removes when they leave the chart: delete
  both by hand, or every role keeps reading every Secret through them. Under
  Argo CD the per-role Roles, hooks too, change only on a sync operation, not
  on a refresh — run one after changing what a role reads.

## release/v0.3.0 — each role reads only the Secrets it consumes

- In a cluster, a process now resolves only the `*_secret` references its own
  role uses: `serve mcp` (the bridge) reads its DPoP key and token-exchange
  client and nothing else, `migrate` the two Postgres passwords it opens,
  and so on (`backend/internal/config/roles.go`). A reference another role
  uses keeps no value in this one, and a boot line names the ones left.
- Nothing changes in what a deployment must provide, nor in RBAC: the chart
  still lets every role read every Secret it names, until the release that
  narrows it per role.

## release/v0.3.0 — sessions are signed ES256 by a key only the minting role holds

- Access and refresh tokens, and the OAuth AS's, are signed ES256 by the key
  at `auth.session_key_path` (ECDSA P-256, PEM PKCS#8 or SEC1) and carry its
  RFC 7638 thumbprint as `kid` (ADR-0047). HS256 is refused everywhere, so
  every session issued before the upgrade ends once and users sign in again.
- `auth.signing_key` and `auth.signing_key_secret` are removed; a config that
  sets either is refused at load. The chart no longer generates
  `<fullname>-auth-signing-key` and ignores `auth.signingKey`, which goes in a
  later release.
- `serve api` serves the session JWKS at `/.well-known/jwks.json` on the IAM
  listener. Every other role verifies by it: set `auth.jwks_url` to that
  endpoint, and `auth.jwks_ca_path` when it is served under a private CA. The
  chart sets both, and `session_key_path` to the key `auth.sessionKey` mounts.
- To rotate, put the new key at `auth.session_key_path` and the old public key
  in `auth.previous_session_public_key_paths` until the refresh-token
  lifetime has passed.
- `task backend:auth:mint-token` signs a dev session with
  `JWT_ALG=ES256 JWT_SECRET="$(cat <key.pem>)" STEP_FLAGS="--kid <kid>"`,
  the kid from the JWKS.

## release/v0.3.0 — the chart mounts a session signing key into the minting role

- The chart now provides the ECDSA P-256 key sessions will be signed with
  (ADR-0047) and mounts it as a file into `auth.sessionKey.roles` (`api`)
  only, at `auth.sessionKey.mountPath`. No Role grants reading it.
- Under ArgoCD or any client-side render, provide the Secret yourself and set
  `auth.sessionKey.existingSecret`: the chart's generated key would change on
  every sync. The key may be PEM PKCS#8 (`openssl genpkey -algorithm EC
  -pkeyopt ec_paramgen_curve:P-256`) or SEC1.
- This release mounts the key and nothing reads it yet; the release that
  switches sessions to ES256 reads it from there.

## release/v0.3.0 — the API-token pepper is a secret of its own

- With `api_token.enabled`, either `api_token.hmac_key` or
  `api_token.hmac_key_secret` is now required, and the config is refused at
  load without one. The pepper is no longer derived from `auth.signing_key`
  (ADR-0047).
- To keep the API tokens already issued, set the pepper to the value the
  server derived: HMAC-SHA256 keyed by `auth.signing_key`, over the bytes
  `paladin-api-token-hmac-v1`, stored raw. Any other value makes every issued
  API token stop verifying.
- The chart generates `<release>-api-token-hmac` when API tokens are on and
  the config names no pepper, as it does the signing key; under ArgoCD set
  `apiToken.hmacKey.existingSecret` or `config.api_token.hmac_key_secret`.
- Only the roles that mint or verify sessions need `auth.signing_key` now: a
  role started without it fails when it builds a session verifier, not in
  every role at startup.

## sdk/python/v0.145.6, sdk/go/v0.145.6 — the Python SDK's fake holds a lease against the chain's ceilings

- Under `strict_auth=True`, the requests a lease holds are reserved against
  the capability's request ceiling and each ancestor's, as the server and
  the Go fake hold them. A lease past them is refused `RESOURCE_EXHAUSTED`
  with limes code `request_limit_exceeded`, and a request elsewhere on the
  chain finds the reserved requests already taken.
- Settling a lease counts the requests made under it on the ancestors.
  Before, they were counted on the leaseholder and below it only.
- A top-up of an expired lease no longer carries what that lease had left.

## release/v0.2.0 — the MCP edge's resource metadata comes from limes

- With `mcp.oauth.enabled`, `mcp.oauth.resource_url` and every
  `mcp.oauth.authorization_servers` entry must be https URLs, and at least one
  authorization server must be named (RFC 9728 §2). Otherwise the server
  refuses to boot. Both are identifiers: the MCP listener may stay plain http
  behind a proxy or ingress that terminates TLS. Compose now names
  `https://localhost:8095/mcp` and `https://localhost:8085`.
- The protected-resource document is now also served where RFC 9728 §3.1 puts
  it for a resource with a path, `/.well-known/oauth-protected-resource/mcp`,
  and the `WWW-Authenticate` challenge points there. The bare
  `/.well-known/oauth-protected-resource` still answers.
- The document is cacheable for an hour (`Cache-Control: max-age=3600`),
  where it was five minutes.
- In a challenge carrying an error, `resource_metadata` now comes after
  `error` and `error_description`. A quote in a description is escaped.

## release/v0.2.0, sdk/python/v0.145.4, sdk/go/v0.145.4 — the SDK fakes spend a request from its lease

- Under `WithStrictAuth` / `strict_auth=True`, a request made under a
  capability's lease of requests, or under an ancestor's, is now spent from
  the lease, as the server spends it: `GetLease` reports it in
  `requests_spent`. A request past what the lease holds is refused
  `RESOURCE_EXHAUSTED` with limes code `lease_requests_exhausted`. Before,
  the fakes counted such a request against the request ceilings and never
  against the lease.
- A top-up holds the requests the open lease had not yet spent, plus the
  top-up, no longer all the requests it was opened with.
- The Go fake now counts and leases through limes's `memstore.UsageStore`.
  So a lease's requests are also reserved against the chain's request
  ceilings, and a lease past them is refused, as on the server.

## release/v0.2.0 — a delegation without `share` carries limes's code

- `CapabilityService.Delegate` from a parent whose caveats lack `share` is
  still `PERMISSION_DENIED`. It now carries the limes code `op_not_allowed`
  and the capability reason in its `ErrorInfo`, as the other refusals limes
  makes do. The message is that problem's title, no longer
  "capability: caller lacks OpShare".

## release/v0.2.0 — billing answers a failing ledger by its limes code

- `BillingService` now answers `UNAVAILABLE`, worth a retry, when the charge
  ledger's store is down or timed out (`store_unavailable`, `store_timeout`),
  or returns a cursor it already returned. Before, all of these were
  `INTERNAL`.

## release/v0.2.0 — a credential presented twice is refused

- The data, IAM and admin planes now answer `INVALID_ARGUMENT` to a call that
  carries more than one `Authorization` header or more than one `DPoP` proof
  (RFC 6750 §2, RFC 9449 §4.3, §7.2). Before, each reader took the first
  value. A client that sends one of each is unaffected.

## release/v0.2.0 — a zero capability duration means what it says

- `capability.verifier_leeway: 0s` now gives no clock skew on `nbf` and `exp`.
  Before, it gave limes's default of 30 seconds.
- `capability.revocation_cache_ttl` and `capability.dpop_nonce.lifetime` must
  now be positive, and the server refuses to boot on zero. Before, limes
  replaced a zero with its own default (2s and 5m) without saying so. The
  shipped configurations set both, so a deployment that keeps them is
  unaffected.

## release/v0.2.0, sdk/python/v0.145.2, sdk/go/v0.145.2 — limes v1.0.0-rc.64: striped tenant aggregates, store codes

- limes migrations `042` and `043` run with the migration job: a table of
  stripes beside each tenant's budget, and revocations marked in one walk per
  statement.
- The meter counts a tenant with no ceiling in stripes instead of on its
  budget's one row, so that tenant's parallel calls stop queueing on the row
  (limes ADR-0022). It is always on. Every replica must run this release
  before one charges: an older one reads the budget without its stripes and
  checks a ceiling set meanwhile against less than was spent.
- **`capability.stripe_unlimited_tenants` is gone.** The configuration is
  strict, so a values file that still sets it stops the server from starting:
  remove the key before deploying.
- Setting a tenant's budget now waits a bounded time for that tenant's calls
  in flight. Past the bound it changes nothing and answers `UNAVAILABLE` with
  limes code `tenant_budget_busy`; send it again.
- New metric `limes_tenant_wait_seconds`, a histogram of how long each metered
  call waited for its tenant's budget row, by `limes_operation`, on the
  Operations dashboard. A wait past 100 ms is logged at WARN by
  `capability-usage`, with the tenant's id.
- A capability call whose database failed now carries limes code
  `store_unavailable` (no connection, the database shutting down or out of
  resources, a serialization failure) or `store_timeout` (a statement past
  the database's own limit) in its ErrorInfo, answered `UNAVAILABLE`: send
  it again after a pause. It carried no limes code before.
- Text that is not valid UTF-8 or holds a NUL is refused as
  `INVALID_ARGUMENT` wherever it reaches the capability library: subjects,
  notes, actors, filters, ops and external refs. It failed as a server
  error before.

## release/v0.2.0, sdk/python/v0.145.1, sdk/go/v0.145.1 — the SDKs stop retrying a permanent refusal

- Both SDKs' default retry no longer repeats a `ResourceExhausted` whose
  limes code the capability library holds permanent — `request_limit_exceeded`,
  `copy_limit_exceeded`, `lease_requests_exhausted`. Such a refusal stands for
  as long as the capability does: get another capability instead.
- `sdk/testdata/error_info.json` lists every permanent code, held to limes's
  `Reason.Permanent` by the Go SDK's tests; the Python SDK exposes the same
  set as `paladin.errors.PERMANENT_LIMES_CODES`.

## release/v0.2.0, sdk/python/v0.145.1, sdk/go/v0.145.1 — capability refusals say the library's title, not its words

- A refusal from the capability library now carries the fixed title of its
  problem as its message, such as "The token does not allow this request",
  instead of the library's own text. That text named resources, capability
  ids, audiences and decoding errors, and limes keeps it for the server's log
  (limes `docs/errors.md`).
- A refusal of the client's own input — `invalid_request`,
  `invalid_caveats`, `invalid_amount`, `delegation_too_wide` — adds after the
  title which part of the request was refused, as the library words it:
  "The delegation asks for more than its parent holds: an op is not among
  the parent's". The detail names a rule, never a value.
- Both fakes refuse a delegated op the parent lacks as the server does, with
  limes code `delegation_too_wide`, where they answered a message of their
  own without it.
- Branch on what stays: the Connect code, the ErrorInfo reason and the limes
  code in its metadata (`paladin.LimesCode`, `paladin.errors.limes_code`).
  A client that matched the old message text must move to them.
- Both SDKs' fakes answer with the same titles and details, held to the
  server by `sdk/testdata/*.json`.

## release/v0.2.0 — transient failures answered with their own codes

- An RPC that fails because the database cannot be reached, or is shutting
  down or starting, now answers `UNAVAILABLE` with a generic message instead
  of `INTERNAL`. A client may retry it. The driver's error stays in the
  server's failure log as the cause.
- An RPC whose caller cancelled it, or whose deadline passed, now answers
  `CANCELED` or `DEADLINE_EXCEEDED` instead of `INTERNAL`, and is logged at
  info rather than error.
- A handler that chose a precise code keeps it; only failures reported as
  `INTERNAL`, `UNKNOWN` or `DATA_LOSS` are reclassified.
- An object, presign or multipart RPC whose collection lookup fails used to
  answer `NOT_FOUND` with the driver's error, the database's address
  included. It now answers `NOT_FOUND` only for a collection that is not
  there; a failed lookup answers `UNAVAILABLE` or `INTERNAL` like any other.
- A capability, metering or tenant-budget RPC that failed with an error the
  capability library did not code answered `UNAVAILABLE`, as if the store
  were down. The library now codes its store's failures itself
  (`store_unavailable`, `store_timeout`), which stay `UNAVAILABLE`; an
  uncoded error is the server's own fault and answers `INTERNAL`.

## release/v0.2.0 — login and OAuth limits shared across replicas

- The login limits (`auth.login_rate_limit_per_subject_per_minute`,
  `auth.login_rate_limit_per_ip_per_minute`) and the `/oauth/token` limits
  (`auth.oauth.token_rate_limit_per_minute`,
  `auth.oauth.token_exchange_rate_limit_per_minute`) now count where
  `middleware.rate_limit.backend` names, like the tenant and token limits
  ([ADR-0046](../adr/0046-rate-limits-off-the-request-path.md)). Each replica
  used to grant the full rate on its own, so the cap was the replica count
  times the setting; it is now the setting.
- The OAuth limit is a sliding one-minute window rather than a token bucket:
  the same number per minute, with no burst carried over from an idle minute.
- A refused login now carries `Retry-After`. A limit the store cannot decide
  refuses the call: a login with `RESOURCE_EXHAUSTED`, a token request with
  `503 temporarily_unavailable`.
- Only the api and admin planes build the rate counter now; the worker,
  dispatcher and ingest no longer connect to Valkey, and the chart lets only
  api and admin out to it.

## release/v0.2.0 — rate limits count off the request path

- The tenant and token rate limits no longer write Postgres on every request
  ([ADR-0046](../adr/0046-rate-limits-off-the-request-path.md)). With the
  default `middleware.rate_limit.backend: postgres`, each replica counts in
  memory and shares its counts every `middleware.rate_limit.sync_interval`
  (`1s`). A tenant can exceed its ceiling by at most
  `(replicas − 1) × rate × sync_interval` — about 3% of a minute's budget at
  three replicas.
- `backend: valkey` counts exactly in a Valkey given under `datastores.valkey`
  (`addr`, `password_secret`, `tls`, `timeout`). Add the password Secret's name
  to `rbac.secretReader.secretNames`.
- When the store does not answer, each replica now enforces the full rate on
  its own instead of admitting every request. `PaladinRateLimitFailingOpen`
  also fires on that, from `paladin_ratelimit_degraded_total`.
- Migration `108` replaces `tenant_rate_buckets` and `api_token_rate_buckets`
  with one UNLOGGED `rate_limit_buckets`; the counts of the minute it runs in
  are dropped. The worker job `tenant_rate_bucket_sweeper` is now
  `rate_limit_bucket_sweeper`.

## release/v0.1.0 — the product's numbering restarts at 0.x

- Product releases are tagged `release/vX.Y.Z` and restart at 0.x
  ([ADR-0045](../adr/0045-the-product-restarts-at-0x.md)); the images and
  charts carry the bare version, `0.1.0` and on. The old `vX.Y.Z` releases
  stay, and are never published again.
- 0.x sorts below every old release. A deployment that takes the highest
  chart or image version must bound it below 1.0 (for Helm,
  `>=0.0.0-0 <1.0.0-0`) or it stays on the old numbering.
- Before 1.0 a breaking change is a minor; read each release's *Behaviour
  changes* and its upgrade section, not the version, to tell whether it
  breaks anything.

## sdk/python/v0.145.0, sdk/go/v0.145.0 — a lease top-up opens a new lease

- `CapabilityService.Lease` on a capability whose lease is open now settles
  that lease — what it spent charged to every ancestor and the tenant — and
  opens a new one under a new id, holding what the old one had left plus the
  request, until the request's TTL from now. It added to the open lease and
  kept its id. A caller that kept a lease's id across a top-up reads it from
  the top-up's answer. Both SDKs' fakes do the same.
- Delegating from a capability whose chain is at the depth limit answers
  `FAILED_PRECONDITION` with limes code `delegation_depth_exceeded`, where it
  named `delegation_too_deep`. Issuing for a tenant whose usage was erased
  answers `FAILED_PRECONDITION` with `tenant_gone`, where it answered
  `UNAUTHENTICATED` with `tenant_erased`; delegating there keeps
  `FAILED_PRECONDITION`, now with `tenant_gone`.
- A capability the revocation store has no record of is refused, where it
  was accepted as not revoked; every capability Paladin issues is recorded.

## release/v0.1.0 — events are matched to subscriptions by the dispatcher

- A producer now records each event once, in a new `event_outbox` table
  (migration 107), and the dispatcher matches it to subscriptions. The
  change that emits an event no longer fails when a subscription is deleted
  at the same moment, and a storage backend's credential rotation no longer
  fails when the dispatcher is wired.
- A subscription receives an event if it existed when the event was
  recorded; one created a moment later does not. See
  `docs/event-delivery-dedup.md`.
- A stalled fan-out does not raise `paladin_outbox_pending`; the new
  `paladin_outbox_recorded` gauge counts the events waiting for it, and
  `PaladinEventFanOutNotDraining` fires on it.

## v42.1.0, sdk/python/v0.143.0, sdk/go/v0.143.0 — a refund emits paladin.capability.refunded

- With `dispatcher.charge_events_enabled` on, a refund that returns spend now
  emits `paladin.capability.refunded`, on the refund's own transaction. The
  server refunds every call that fails after charging, so a subscriber summing
  `paladin.capability.charged` amounts must subtract these, or it counts spend
  the ledger has returned. A filter matching `kind == "capability"` receives
  both.
- `paladin.capability.charged` gains `data.charge_id`, the charge's ledger id,
  which a refund event names as the charge it returns from.

## v42.1.0 — `paladin.tenant.trashed` reaches subscribers when it happens

- A tenant in the trash is frozen, and its pending events wait for a restore.
  The event announcing the trash waited with them, so a subscriber learnt a
  tenant had been trashed only after it was restored, and never if it was
  purged. `paladin.tenant.trashed` is now delivered at once; every other
  event of a trashed tenant still waits.

## v42.1.0 — a filter on a missing map key no longer fails

- In every CEL filter and lifecycle rule, `labels`, `tags` and `metadata`
  read a key they do not hold as `""`, as a NULL column reads. A filter such
  as `tags["env"] == "prod"` used to fail the whole list with
  `INVALID_ARGUMENT` ("no such key") whenever one row on the page lacked
  `env`; it now matches the rows that hold the pair.
- `has(tags.env)` and `"env" in tags` still test whether the key is
  present. `tags["env"] == ""` matches a missing key and a key set to `""`
  alike; tell them apart with `has`.

## v42.0.0, sdk/go/v0.137.0, sdk/python/v0.138.0 — a capability that is no longer good is UNAUTHENTICATED

- A capability the server cannot accept as a credential — not issued by it,
  malformed, expired or not yet valid, revoked, past its delegation depth,
  presented without its proof or under the wrong scheme, or to a plane its
  audience does not name, and a Biscuit copy that widens its capability — is
  refused `UNAUTHENTICATED`, was `PERMISSION_DENIED`. The reason in the
  `ErrorInfo` is unchanged. A client that treated `PERMISSION_DENIED` as
  "replace the capability" checks `UNAUTHENTICATED`, or the reason.
- A capability that is good and does not allow the call — an operation,
  resource or idempotency key its caveats refuse, a delegation wider than its
  parent — stays `PERMISSION_DENIED`. So does an operation on a record that is
  revoked or expired, such as leasing for a revoked child.
- The SDK fakes (`paladintest`, `paladin.testing`) answer the same, and the MCP
  bridge tells a model why a capability was refused.

## v42.0.0, sdk/go/v0.137.0, sdk/python/v0.138.0 — managing capabilities spends no request

- A call of `CapabilityService` presented with a capability — `Delegate`,
  `Lease`, `GetLease`, `SettleLease`, `Get`, `List` and the rest — no longer
  counts against that capability's `max_requests`, nor its ancestors'. A
  capability at its request limit can still delegate, lease and settle; its
  limit bounds the work done under it. Every other caveat is still checked,
  and the tenant's rate limit still applies.
- The SDK fakes (`paladintest`, `paladin.testing`) count requests the same
  way.

## v42.0.0 — folder listings walk an index

- Migration `105` builds `idx_objects_collection_path_c` on `objects
  (collection_id, path COLLATE "C")` concurrently. Uploads keep working
  while it builds; on a large `objects` table the migrate Job runs for as
  long as the build takes (minutes per ten million objects), and the
  index adds about 14% to the size of the table with its indexes.
- Migration `106` lists a collection's folders by walking that index, one
  probe per folder: the root of a 10M-object collection no longer reads
  every key. The folders returned are unchanged.

## v42.0.0 — an agent leases budget for what it delegated

- `CapabilityService.Lease`, `GetLease` and `SettleLease` accept a
  presented capability holding the `share` op, as `Delegate` does: it
  leases for itself or for any capability delegated from it, in its own
  tenant, with no Cedar check. A Biscuit copy is refused
  (`FAILED_PRECONDITION`); a capability not below it, or revoked, is
  `PERMISSION_DENIED`.
- Both SDKs' fakes (`paladintest`, `paladin.testing`) serve the three lease
  calls with the server's rule of who may lease; a lease's spent amount
  stays zero there, as the fakes count no budget.

## v42.0.0, sdk/go/v0.135.0 — limes v1.0.0-rc.31

- The limes schema moves to version 36. pgstore v0.60.0 migrates it on
  start, and keeps a token exchange's record until its subject token
  expires.
- New limes codes for budget leases reach the wire: `lease_exhausted` and
  `lease_requests_exhausted` are `RESOURCE_EXHAUSTED`; `lease_not_found`,
  `lease_nested` and `leasing_disabled` are `FAILED_PRECONDITION`.
- **`capability.revocation_cache_max_stale`** (default `30s`, at most
  `1h`): while the revocation store fails, a cached answer stands in for
  this long past its TTL instead of refusing every capability. Each stale
  answer is logged at WARN and counted by `limes.revocation_cache.stale`.
  A revocation made during the outage goes unseen for as long; set `0` to
  fail closed as before.
- **Budget leases.** `CapabilityService.Lease` holds budget and requests
  of a capability's chain for it in advance, so its charges stop queueing
  on every ancestor and the tenant; `GetLease` reads it and `SettleLease`
  ends it, charging what was spent. Lease and SettleLease are gated as
  `Issue`, GetLease as reading a capability. An expired lease is settled
  by the capability purger, a revoked capability's by the revoke.
- **`capability.budget_leases`** (default `true`) lets `Lease` open
  leases. Turn it off while any replica still runs a release before this
  one; `Lease` is then refused with limes code `leasing_disabled`.

## sdk/python/v0.135.0 — the limes code of every capability error

- Every error that comes from the capability library carries its limes code
  — `budget_exceeded`, `revoked`, `not_found`, `store_unavailable`, … — in
  the `google.rpc.ErrorInfo` of domain `paladin`, under the metadata key
  `limes_code`, beside the reason a refusal already carried. An error with a
  code and no reason now has an `ErrorInfo` with an empty reason.
- The Go SDK reads it as `Error.LimesCode` and `paladin.LimesCode(err)`; the
  Python SDK as `PaladinError.limes_code` and `paladin.limes_code(err)`.
  Both SDKs' fakes send it as the server does.

## v42.0.0 — revoke an agent run's capabilities

- `CapabilityService.RevokeRun` revokes every capability of one agent run in
  a tenant — the run's `subject.run_id` — and releases their holds at once.
  The caller's own tenant's run, or any tenant's for `platform.admin` and
  `platform.capability-issuer`; gated by `RevokeCapability`. A repeat revokes
  nothing.
- `CapabilityService.List` takes `run_id`, listing what `RevokeRun` would
  revoke.
- The console offers both on a capability that names its run.

## v41.4.0 — each tenant's spend series in one read

- `BillingService.ListTenantTimeSeries` returns the spend series of up to 50
  named tenants, in the order named, from one sum of the ledger across them:
  a trend beside each tenant a list shows. It is the platform admin's, as
  `GetPlatformTimeSeries` is.
- The dashboard's budget alerts draw a 30-day spend trend beside each tenant.

## v41.4.0, sdk/go/v0.131.0, sdk/python/v0.132.0 — capabilities across every tenant

- `CapabilityService.List` with no `tenant_id` lists every tenant's
  capabilities in one id order, each naming its tenant in
  `subject.tenant_id`, for `platform.admin` and `platform.capability-issuer`.
  Anyone else asking without a tenant is refused with `PermissionDenied`;
  before, a missing `tenant_id` was `InvalidArgument` for everyone.
- limes v1.0.0-rc.30 with pgstore v0.55.0, exchange v0.15.3, otelmetric
  v0.13.2 and biscuit v0.1.14.

## v41.4.0 — policy history names a backend by its name

- `PolicyService.ListPolicyVersions` reads `storageBackends/{backend}` and
  `storageBackends/{backend}/buckets/{bucket}` with the backend's name, as
  every other admin RPC does. It refused those names before, so a backend's
  and a bucket's history could not be read from the console; a backend's
  row uuid no longer resolves there.

## v41.4.0, sdk/go/v0.130.0, sdk/python/v0.131.0 — capabilities acting for a user

- `UserService.ListUserCapabilities` (IAM) lists the capabilities acting on
  a user's behalf: those an agent exchanged under the user's OAuth grants,
  and those delegated from them, newest first; `grant_id` narrows them to
  one grant's. A user may list their own,
  without the admin audience; a tenant admin those of the tenant's users.
- The new Cedar action `ReadUserCapabilities` has the same built-in permits
  as `ReadOAuthGrants`. A tenant policy that forbids `ReadOAuthGrants` should
  forbid it too.

## sdk/python/v0.130.1 — Python SDK on connectrpc 0.13

- The Python SDK requires `connectrpc>=0.13,<0.14` and
  `protobuf-py>=0.7,<0.8`; its stubs are regenerated for them. An
  environment that pins connectrpc 0.12 or protobuf-py 0.6 must move with it.

## v41.4.0 — limes v1.0.0-rc.27

- `CapabilityService.Revoke` releases the revoked capability's open holds,
  and those of the capabilities delegated from it, at once. Before, they
  counted against the tenant's budget until they expired. A revoke retried
  after a failed release finishes it.
- pgx is on 5.12, with pgstore v0.54.1, which implements the interface pgx
  5.12 widened.

## v41.4.0, sdk/go/v0.129.0, sdk/python/v0.130.0 — a tenant's holds on its budget

- `TenantBudget.reserved` is what the tenant's open holds keep from the
  budget, counted against the cap as spend is.
- `TenantBudgetService.ListReservations` lists those holds, soonest to
  expire first, a page at a time. It is a read, allowed to whoever may read
  the tenant's budget.

## v41.4.0, sdk/go/v0.128.1 — limes v1.0.0-rc.25

- pgstore v0.53.0 adds migration `031`, applied at startup: it indexes the
  holds by tenant (`CREATE INDEX CONCURRENTLY`).
- Deleting an OAuth client releases its capabilities' holds in every tenant
  in one pass, so a deletion retried after a failed release still releases
  them. Before, a retry released nothing and the holds counted against the
  budgets until they expired.
- An MCP server that exchanges an agent's token a second time, for other
  planes, is now told the token was exchanged already, still as
  `invalid_target`.

## v41.4.0, sdk/go/v0.128.0, sdk/python/v0.129.0 — the capability list takes an OAuth session

- `CapabilityService.List` takes `session`: the capabilities exchanged under
  that OAuth session, a grant's id — what revoking the grant revokes. The
  fakes in `paladintest` and `paladin.testing` filter on it too.
- The console's grant panel on a user's page links to those capabilities;
  the capability list reads the session from `?session=`.

## v41.3.0, sdk/go/v0.127.0, sdk/python/v0.128.0 — a capability shows the OAuth grant it was exchanged under

- `Capability` carries `session` (the OAuth grant's id), `on_behalf_of` (the
  user the subject acts for) and `client_id`, output only; `List` and `Get`
  set `session`.
- The console's capability list and detail link a delegated capability to
  its grant on the user's page.

## v41.3.0 — deleting an OAuth client revokes its capabilities

- `OAuthClientService.DeleteOAuthClient` now revokes every capability
  exchanged under the client, in every tenant, and releases their holds.
  Before, they stayed usable until their tokens expired.
- Deleting a client already gone still runs the revocation before answering
  `NOT_FOUND`, so a retry finishes a delete whose revocation failed; that
  failure answers `UNAVAILABLE`.
- Revoking a grant's session, from the console or by the client, releases
  the revoked capabilities' holds at once instead of when they expire.

## v41.3.0, sdk/go/v0.127.0 — limes v1.0.0-rc.24

- pgstore v0.52.1 adds four migrations, applied at startup:
  - `027` rebuilds the client and session indexes to span tenants
    (`CREATE INDEX CONCURRENTLY`);
  - `028` replaces the revocation notify trigger, sending a large
    revocation in parts;
  - `029` adds `limes.capabilities.run_id` and backfills it from each
    capability's agent principal — a full pass over the table;
  - `030` indexes it (`CREATE INDEX CONCURRENTLY`).

## v41.3.0 — revoking a connected application stops its capabilities

- Revoking an OAuth grant from the console (`UserService.RevokeOAuthGrant`)
  now also revokes every capability exchanged under the grant's session, as
  the client's own `/oauth/revoke` already did.
- Revoking a grant that is already revoked succeeds instead of answering
  `NOT_FOUND`, so a call that failed part-way is finished by a retry. A grant
  that is not the user's is still `NOT_FOUND`.
- If the capabilities could not be revoked, the call answers `UNAVAILABLE`;
  retry it.

## v41.3.0 — the admin API answers capability errors by limes code

- A capability or tenant-budget store failing under the admin API is
  `UNAVAILABLE`, worth a retry, not `INTERNAL`. The caller is told only to
  retry; the store's error is logged as the failure's `cause`.
- A limes refusal the admin API answers — a delegation wider than its
  parent, a revoked or expired parent — carries the capability reason
  (`ERROR_REASON_CAPABILITY_*`) it carries when verified.

## v41.2.0 — verifying and metering a capability answer alike

- A spent request or copy limit refused while verifying a capability is
  `RESOURCE_EXHAUSTED`, not `PERMISSION_DENIED`, as it already was while
  metering.
- The server's own fault while verifying a capability is `INTERNAL`, not
  `UNAVAILABLE`, and is no longer worth retrying.
- A server-side metering failure no longer tells the caller the store's
  error text; the cause is logged.

## v41.2.0 — metering errors answer with what a retry can mend

- A metering error that is the server's own fault — a misconfiguration, a
  call scoped to the wrong tenant, a broken invariant — is now `INTERNAL`,
  not `UNAVAILABLE`, so clients stop retrying it.
- A refusal of the capability met while metering is `PERMISSION_DENIED`, as
  the same refusal is when the capability is verified, and a record that is
  already there is `ALREADY_EXISTS`.
- `UNAVAILABLE` is left for a failing dependency — the store, the keys, the
  revocation upstream — which a retry may find recovered.

## v41.2.0 — ending an OAuth grant revokes the capabilities it was exchanged for

- **Migration time.** pgstore adds `client_id`, `on_behalf_of` and
  `session` columns to `limes.capabilities`, fills the first two from every
  existing record in one `UPDATE`, and builds four indexes `CONCURRENTLY`. On
  a large table the migration takes longer, and the `UPDATE` holds the rows
  it rewrites while it runs.
- **OAuth access tokens carry `sid`**, the grant's refresh-token family.
  Revoking a grant (`/oauth/revoke`), or a replayed refresh token revoking
  its family, now revokes the capabilities the grant's tokens were exchanged
  for at once.
- Capabilities issued before the upgrade record no session, so ending a
  session does not reach them; they expire with their token as before.

## v41.2.0 — the MCP exchange issues one capability per token

- **A paladin-mcp token is exchanged for one capability**, whichever replica
  exchanges it, and that capability lives as long as the token. Revoking it
  now also refuses the token's later exchanges (`invalid_grant`) until the
  agent's client fetches a new token, where before the next exchange issued
  a fresh capability. Nothing to configure.

## v41.1.0 — limes v1.0.0-rc.18: PostgreSQL 15 and pgstore's DPoP replay cache

- **PostgreSQL 15 or later.** pgstore v0.45 reads capability records through
  a `security_invoker` view, which an earlier PostgreSQL cannot create; the
  migration fails there.
- **DPoP proof ids move to `limes.dpop_seen_proofs`.** pgstore keeps the
  replay cache now, and migration `104` drops Paladin's `dpop_seen_proofs`.
  The new table starts empty: a proof accepted in the minute before the
  upgrade could be presented once more in that minute. Nothing to do.

## v41.1.0, sdk/go/v0.126.1, sdk/python/v0.127.1 — limes v1.0.0-rc.14: a capability no request can use is refused

- **`max_requests` is at least 1.** `CapabilityService.Issue` and
  `Delegate` refuse `max_requests: 0` as `INVALID_ARGUMENT`: a capability
  that may make no request can do nothing, and limes no longer issues one.
  To stop a capability, revoke it; to bound it, set a limit of 1 or more, or
  `unlimited_requests`. Capabilities issued before the upgrade keep their
  ceilings. The console's issue dialog asks for at least 1.
- A Biscuit copy's own `max_requests` may still be 0.

## v41.1.0 — the MCP server acts through a capability that acts for its user

- **The token-exchange grant issues a capability** (ADR-0041). `/oauth/token`
  with `grant_type=urn:ietf:params:oauth:grant-type:token-exchange` answers
  with one limes capability for every plane the user may hold
  (`issued_token_type` `https://github.com/oleg-tkachuk/limes/exchange#capability`),
  no longer with an IAM access token per plane. `audience` names planes by
  their labels, `data`, `admin` and `iam`, and may repeat. The MCP server
  is its only client and moves with it; nothing to do there.
- **The grant needs `capability.enabled`.** A seed client with
  `token_exchange: true` and the capability subsystem off refuses to start.
- **An agent session is revocable on its own.** Each MCP caller's calls
  carry a capability issued under `<capability.issuer_name>/mcp`; revoking
  it stops the session without signing the user out. The audit log's
  `relayed_by` still names the MCP server's exchange client.
- **A user's roles and status apply at the next call.** The planes read
  the user behind a delegated capability on every call, so a role removed
  or a user disabled stops their agents at once.
- **A tainted object is closed to MCP agents.** The delegated capability
  has no `allow_tainted_read`, so a read of a flagged object through the
  MCP server is refused, as for any agent's capability; under the plane
  tokens it was not. A person reads it through their own session.
- **A caller that sends its own capability keeps it.** The MCP edge then
  forwards that capability alone; it no longer forwards the caller's
  `paladin-mcp` token, which no plane accepts.

## v41.0.0, sdk/go/v0.126.0, sdk/python/v0.127.0 — limes v1.0.0-rc.11

- **Every capability is reissued.** limes issues one token format, an RFC
  9068 access token (`typ: at+jwt`), and refuses the earlier
  `limes-cap-v6+jwt` tokens and their Biscuits. Capabilities issued before
  the upgrade stop working; issue them again.
- **`capability.signing_key_kid` names a `limes:` kid.** limes signs and
  verifies only under a kid in its namespace; a set kid without the prefix
  stops the server at startup. The kid derived when it is empty already has
  it.
- **A capability names its OAuth client** (RFC 9068 `client_id`): the
  client the issuer acts for, or `paladin` when it acts for none.
- **Migrations of limes's own schema** (pgstore v0.42) run with the server's;
  nothing to do.

## v40.3.0 — policy history names older writers, and agents can read it

- **Migration `103`** fills in `written_by_tenant_id` for the versions
  written before `102` whose `written_by` is a user's id; a writer that is no
  user stays without one. Nothing to do.
- **MCP tool `paladin_list_policy_versions`** reads a policy layer's
  history, page by page. It matches `paladin_list_*`, so the `read_only` and
  `agent_safe` profiles carry it. Additive.

## v40.3.0, sdk/go/v0.125.0, sdk/python/v0.126.0 — a policy version names its writer's tenant

- **`PolicyVersion.written_by_tenant_id`**: the writer's own tenant, in which
  `written_by` names a user — a platform admin editing another tenant's
  policy is recorded under the platform tenant. Absent with `written_by`, and
  for versions written before it was recorded. Additive.
- **Migration `102`** adds the column and records it; the pool sets
  `paladin.actor_tenant` beside `paladin.actor`.

## v40.3.0, sdk/go/v0.124.0, sdk/python/v0.125.0 — a policy layer keeps every text it has held

- **`PolicyService.ListPolicyVersions`** pages through one layer's texts,
  newest first (`PolicyVersion`: `version`, `cedar_policy`, `written_by`,
  `written_at`). The layer is named as `storageBackends/{id}`,
  `storageBackends/{id}/buckets/{name}`, `tenants/{id}` or
  `tenants/{id}/collections/{name}`; gated as `GetEffectivePolicy` is.
  Additive.
- **Migration `101`** adds `policy_versions` and the triggers that fill it
  on every policy write, and seeds version 1 from each layer that already
  holds a policy. `written_by` is the writer's subject, absent for a write
  no request made — the seeded versions among them.
- The pool now sets `paladin.actor` on every connection it hands out; a
  tool connecting with its own pool records no writer.

## v40.2.0, sdk/go/v0.123.0, sdk/python/v0.124.0 — the object listing narrows and counts by state and content category

- **`ListObjectsRequest` gains `facets` and `count_facets`.** `facets`
  (`ObjectFacets`) narrows the listing to the states and the content
  categories (`ObjectContentCategory`: image, video, audio, text, PDF, JSON,
  other) it names, as conjuncts of `filter`. With `count_facets` the first
  page's answer carries `facet_counts` for facets `state` and
  `content_category`, each counted without its own choices, and
  `facet_counts_exact`, false when the count stopped at its scan cap of
  10 000 objects. No counts come back for a collection whose policies decide
  object by object. Additive.
- The SDK fakes refuse `facets` and `count_facets` with `UNIMPLEMENTED`, as
  they do `filter`.

## v40.2.0, sdk/go/v0.122.0, sdk/python/v0.123.0 — the API says what each capability operation unlocks

- **`CapabilityService.ListOperationGrants`** returns a row for each
  operation a capability's caveats can name, with its `basis`
  (`CapabilityGrantBasis`): `BUILTIN` with the Cedar `actions` the built-in
  policy grants in the capability's own tenant; `TENANT_POLICY` for `manage`,
  which needs a tenant policy; `PAIRED` for `object:presign`, asserted beside
  the `paired_ops` that grant the action; `CAVEATS_ONLY` for `share`, whose
  `procedures` (`Delegate`) ask no policy. Gated on `ReadCapability`.
  Additive.
- The console shows it when a capability is issued and on its record.

## v40.2.0 — a capability does what its caveats allow without a tenant policy

- **A capability is now permitted, in its own tenant, the data-plane actions
  of the operation its caveats admitted** (ADR-0038): `get`/`list` →
  `GetObject`, `PresignGet`; `put` → `PutObject`, `PresignPut`,
  `UpdateObject`, `CopyObject`; `object:tag` → `UpdateObject`. Before, a tenant with no stored policy
  refused these with "denied by policy". A tenant that relied on that
  default to keep issued capabilities inert must add a `forbid`, for example
  `forbid (principal, action, resource) when { principal has kind && principal.kind == "capability" };`.
- **Cedar context gains `capability_op`** (String): the operation a
  capability's caveats admitted for the request, `""` without one. Tenant
  policies may read it. Additive.

## v40.2.0, sdk/go/v0.120.0, sdk/python/v0.121.0 — the configuration's defaults beside the running one

- **`GetConfigResponse` gains `defaults_yaml`**: the configuration a
  deployment runs on where it sets nothing, in the running one's shape and
  redaction. Additive.
- The console's `/config` Compare opens on the defaults, so an operator sees
  every setting the deployment changed; a pasted `config.yaml` is one click
  away.

## v40.1.0, sdk/go/v0.119.0, sdk/python/v0.120.0 — the audit log narrows and counts by plane, outcome and service

- **`ListAuditLogRequest` gains `facets` and `count_facets`**. `facets`
  (`AuditFacets`) narrows the log to the planes (`actor_audience`), outcomes
  (`AuditOutcome`) and services it names; with `count_facets` the first
  page's answer carries `facet_counts`, each facet counted without its own
  choices. An entry's service is its action's `pkg.Service`, or the action
  itself for one of the server's own. Additive.
- **Migration `100`** replaces `list_audit_entry_ids` with a version taking
  the facets and adds `audit_service`; nothing to do.
- The console's audit log filters by plane, outcome and service with counts.

## v40.0.0, sdk/go/v0.118.0, sdk/python/v0.119.0 — limes v1.0.0-rc.4

- **`CapabilityServiceRevokeBiscuitResponse` gains `already_revoked` and
  `revocation`**, as the capability's own revoke answers: a second revoke of
  a copy keeps the first entry and says so. Additive.
- **The capability metrics limes exports are renamed** (otelmetric
  v0.8–v0.9): the attributes `outcome`, `unit_code` and `tenant_id` are
  `limes.outcome`, `limes.unit_code` and `limes.tenant_id`; the revocation
  cache's `kind` is `limes.revocation_cache.kind`, `…clears_revoked` is
  `…narrow_clears` and `…last_sync_loss` is `…last_sync_loss_time`. Update
  queries, dashboards and alerts that read them.
- **`capability.revocation_cache_ttl` or `revocation_cache_synced_ttl`
  above 24 hours is refused at startup**: limes now caps how long its
  revocation cache trusts an answer, and caches for the longer of the two.
- **A capability listing's page token is bound to its tenant**: one handed
  back for another tenant is refused. A token issued before the upgrade is
  refused once; start again from the first page.
- **`paladin_capability_charges_total` is gone**: limes counts every charge
  attempt itself, as `limes_charge_decisions_total` with `limes_outcome`
  (`allowed`, `budget_exceeded`, `tenant_budget_exceeded`, …, `error`) and
  `limes_tenant_id`. The chart's `PaladinCapabilityChargesRefused` and the
  bundled dashboard read it; `capabilityChargesRefused.refusedOutcomes`
  defaults to `budget_exceeded` and `tenant_budget_exceeded`, so an override
  naming the old outcomes needs the new ones. A charge in another currency
  is `error` there, and no longer fires the alert. Point your own queries and
  alerts at the new series; `paladin_capability_charge_amount` stays.
- **The ledger's old charges can be removed**: with
  `worker.jobs.capability.purge_charges: true` the capability purger removes
  the charges taken more than `charges_older_than` ago (default and minimum
  9624h, 401 days), as limes's ledger housekeeping does. Off by default; a
  removed charge leaves every billing sum.

## v39.4.0, sdk/go/v0.117.0, sdk/python/v0.118.0 — operation listings narrow and count by state and type

- **`ListOperationsRequest` gains `facets` and `count_facets`** on both the
  admin and the data plane. `facets` (`OperationFacets`) narrows the listing
  to the states and types it names; with `count_facets` the first page's
  answer carries `facet_counts` (`FacetCount`): for facet `state` each
  `OperationState`'s name, for `type` each type, each facet counted without
  its own choices. Additive; a caller that sets neither sees no change.
- The console's operations page filters by state and type with counts in
  place of its single-choice state filter.

## v39.4.0 — the data and IAM planes record what an action changed

- **An audit entry of the data or IAM plane carries `state_before_json` and
  `state_after_json`**, as the admin plane's does: the object, its lock or
  its tags around an object action, the user or the user's settings around
  an IAM one, read through their own Get and redacted. A batch records its
  request alone: its operation records what each object came to.
- Each audited action that records no state says why in
  `backend/internal/app/audit_state_test.go`.

## v39.4.0, sdk/go/v0.116.0, sdk/python/v0.117.0 — an audit entry records the resource before and after

- **`AuditLogEntry` carries `state_before_json` and `state_after_json`**:
  the resource an admin action changed, as its own Get read it just before
  and just after the action, secret fields redacted. A create records only
  the after — its answer — and a delete only the before. The reads are not in
  the action's transaction, so a concurrent change can fall between them.
  The deprecated `before_json` and `after_json` stay empty.
- **Migration `099`** adds the two columns to `audit_log`; nothing to do.
- The console's audit entry gains a Changes tab listing the fields that
  changed.

<!-- end of sections -->

## v39.4.0, sdk/go/v0.115.1, sdk/python/v0.116.1 — the Python fake refuses an unknown capability as the server does

- **`paladin.testing` under `strict_auth` refuses a capability it did not
  issue with `PERMISSION_DENIED` and reason `CAPABILITY_INVALID_TOKEN`**, as
  the server and `paladintest` do, rather than `capability: invalid
  signature` with no reason. A test that matched the old message must match
  the reason instead; the message stays the fake's own.

## v39.4.0, sdk/go/v0.115.0, sdk/python/v0.116.0 — an operation names a copy's key prefix and a tag update's tags

- **`OperationTarget` carries `destination_key_prefix` and `tags`**: what
  a copy and a tag update asked for, beside the collections and `replace`
  it carried already, so a retry of the objects an operation could not act
  on asks for the same thing. The console's Retry failed now offers it for
  both. Nothing else changes.

## v39.4.0, sdk/go/v0.115.0, sdk/python/v0.116.0 — preview what a tenant purge removes

- **`TenantService.PreviewPurgeTenant`** answers, changing nothing, what
  `PurgeTenant` would remove with a tenant — its API tokens and event
  subscriptions by name (the first 50 of each, with counts of all), how many
  capabilities — and what would refuse it: one `PurgeBlocker` for each kind
  of row the tenant still owns (collections, buckets, users). It asks what
  `PurgeTenant` asks of the caller, and reads an active tenant as well as a
  trashed one. Nothing else changes.

## v39.4.0, sdk/go/v0.114.0, sdk/python/v0.115.0 — the fakes seal a real Biscuit

- **`paladin.testing`'s Biscuit is a real one with the `biscuit` extra**,
  as `paladintest`'s is, so `paladin.attenuate` narrows it and a narrowed
  copy under `strict_auth` is held to its narrowing as the server holds it.
  Without the extra it stays a stand-in.
- **`paladintest`'s Biscuit is a real one**, so `paladin.Attenuate` narrows
  it; a narrowed copy presented under `WithStrictAuth` is held to its
  narrowing as the server holds it. A test that compared the Biscuit with
  a fixed prefix must stop.
- **Under `WithStrictAuth` a capability the fake did not issue is refused
  in the verifier's words**, as the server refuses it — `PermissionDenied`
  with an `ErrorInfo` reason such as `CAPABILITY_INVALID_TOKEN` — rather
  than `capability: invalid signature`, which the server never sent.

## v39.4.0, sdk/go/v0.113.0, sdk/python/v0.114.0 — the fakes name a release on every response

- **`paladintest` and `paladin.testing` set `X-Paladin-Version` on every
  response**, as the server does, so an error from either fake carries a
  server version: `paladintest.ServerVersion` on `*paladin.Error`'s
  `ServerVersion`, `paladin.testing.SERVER_VERSION` on `PaladinError`'s
  `server_version`. A consumer test that reports a contract skew can now
  run against the fake. Nothing else changes.

## sdk/python/v0.113.0 — the Python fake holds a capability to its caveats

**Python SDK:** the first release that carries this section.

- **`paladin.testing` under `strict_auth=True` checks a capability its
  `CapabilityService` issued or delegated as the server does**, as the Go
  fake already does: the plane its audience names, its request ceiling and
  its ancestors', and each call's operation and resource. The refusals carry
  the server's code, `ErrorInfo` reason and message, held to the server's by
  `sdk/testdata/capability_refusals.json`.
- **A consumer test may now fail for a real reason.** One that issued a
  capability for `paladin.AUDIENCE_DATA` (`paladin-data`) rather than
  `Plane.DATA` (`data`), or that calls outside the caveats it issued, passed
  before and fails on the cluster; it now fails in the test too. Fix the
  capability, not the test.

## v39.4.0, sdk/go/v0.112.0, sdk/python/v0.112.0 — a platform admin reads another tenant's operations

**Server:** the first release that carries this section. **SDKs:** the first
release that carries it.

- **`PlatformOperationService.ListOperations` takes `tenant_id`**: the tenant
  whose operations to list, as `ListAuditLogRequest.tenant_id` names one.
  Empty is the caller's own, as before. A caller other than a platform admin
  that names another tenant is refused with `PermissionDenied`.
- **The console's tenant History** names the tenant, so a platform admin on
  another tenant's page sees the batches its collections ran, which it did
  not before.

Additive: no action needed.

## v39.4.0, sdk/go/v0.112.0 — the Go fake holds a capability to its caveats

**Go SDK:** the first release that carries this section.

- **`paladintest` under `WithStrictAuth` checks a capability its
  `CapabilityService` issued or delegated as the server does**: the plane its
  audience names, its request ceiling and its ancestors', and each call's
  operation and resource. The refusals carry the server's code, `ErrorInfo`
  reason and message, and a backend test holds the fake to them.
- **A consumer test may now fail for a real reason.** One that issued a
  capability for a bearer audience (`paladin.AudienceData`, `paladin-data`)
  rather than a plane's label (`paladin.PlaneNames(paladin.PlaneData)`), or
  that calls outside the caveats it issued, passed before and fails on the
  cluster; it now fails in the test too. Fix the capability, not the test.
- A capability from `IssueCapability(tenant)` carries no caveats and is
  checked as before. The budget is not counted, as the server counts none
  unless a price per request is set.

## v39.4.0, sdk/go/v0.112.0 — limes v1.0.0-rc.1: a revoke is written whatever the capability's state

**Server:** the first release that carries this section.

- **limes v1.0.0-rc.1, pgstore v0.35.1, otelmetric v0.6.2.** The candidate is
  limes v0.117.0's code under the next major; nothing in its API changed.
- **Migrations `019` and `020`** run at startup, as pgstore's do. `019` has
  `limes.is_revoked` answer from `limes.revocation_lineage`'s walk, so the two
  never disagree; `020` recreates `revocation_lineage` with a `known` column.
  The `postgres-limes-schema` health row now wants `20`. Deploy the schema
  with the binary that needs it, as before.
- **A capability not on record is not cached.** `RevocationLineage` reports
  it as not found, and the revocation cache keeps no answer for it, which no
  ancestor's revocation could clear.
- **A revoke writes its entry whatever the capability's state**, and pgstore
  reads a revoked capability's state for `before` under its row lock.
- **The revocation cache holds the synced TTL only while every revocation
  signal listens**, and pgstore's watcher now notices a connection that died
  without an error. Paladin runs one watcher per replica, so the rule in
  ADR-0037 is unchanged.

Additive: no action needed beyond deploying the migrations with the binary.

## v39.3.0, sdk/go/v0.111.0, sdk/python/v0.111.0 — limes v0.116.0: a revoke says what the capability was, and the cache follows its watcher

**Server:** the first release that carries this section.

- **`CapabilityService.Revoke` answers `before`**: the capability's
  disposition just before the call, by the rules `disposition` is read by.
  Only a revoke of an `ACTIVE` one stopped something new; one already
  revoked through an ancestor, or expired, still gets its entry for the
  audit, and answers `REVOKED` or `EXPIRED` with `already_revoked` false.
  The console says which.
- **`capability.revocation_cache_synced_ttl`** (default `30s`) is how long a
  revocation answer is cached while the revocation watcher listens, and every
  revocation clears what it outdates at once. `capability.revocation_cache_ttl`
  (default `2s`) bounds it before the watcher's first `LISTEN` and while it
  reconnects: losing the connection cuts every cached answer back to it at
  once. A synced TTL shorter than `revocation_cache_ttl` is raised to it, so
  a deployment that set the TTL above `30s` keeps it for both. A negative
  `revocation_cache_ttl` is refused by the config schema; the old comment
  that one disables the cache was wrong, as limes refuses it at startup.
- **The health page has a `capability-revocations` row**: unhealthy, never
  critical, while the watcher does not listen, with when it last lost its
  connection, and how often it has connected, lost its connection and passed
  a notification on.
- **The revocation cache's metrics gain** `limes.revocation_cache.clears_revoked`,
  `.clears_without_lineage`, `.lineage`, `.synced`, `.syncs`, `.syncs_lost`,
  `.last_sync_loss`, `.signals` and `.signals_whole`. `synced` at 0, or
  `syncs_lost` growing with `syncs`, is the watcher losing its connection.
- **limes v0.116.0, pgstore v0.35.0, otelmetric v0.6.0.** No migration. The
  cache is built with `RequireLineage`, so a decorator of the capability
  store that drops `RevocationLineage` fails startup rather than turn every
  revocation into a whole clear.

Additive: no action needed.

## v39.3.0, sdk/go/v0.110.0, sdk/python/v0.110.0 — a revoke says what it did, and a capability what stopped it

**Server:** the first release that carries this section.

- **`CapabilityService.Revoke` answers `already_revoked` and `revocation`**:
  whether the capability had an entry of its own before the call, and the
  entry that stands — the first one, which a second revoke keeps. One stopped
  only through an ancestor had none, so its first revoke writes it.
- **`CapabilityService.Get` answers `stopped_by`** for a revoked capability:
  its own entry, or that of its nearest revoked ancestor, with that
  capability's id. `revocation` keeps its meaning: the capability's own entry.
- **limes v0.114.0, pgstore v0.33.0.** Migration `018` names the revoked
  capabilities in pgstore's notification, so a revocation clears only the
  cached answers it outdates rather than every replica's whole cache. A
  revoke of a capability whose parent is revoked already sends none, since
  nothing cached of it can be stale. Migration `014` now builds its indexes
  concurrently; a store that ran it before is unaffected.

Additive: no action needed.

## v39.3.0, sdk/go/v0.109.0, sdk/python/v0.109.0 — the platform's spend over time

**Server:** the first release that carries this section.

`BillingService.GetPlatformTimeSeries` is `GetTenantTimeSeries` over every
tenant's charges: what the platform was charged, a bucket at a time, in the
unit most of the period's charges are in. It reads every tenant's rows, so
it is gated as `ListTenantSpend` is: `ReadBilling` and the `platform.admin`
role. The console's Billing page charts it. Additive: no action needed.

## v39.3.0 — limes v0.112.0: a page token keeps its filters

**Server:** the first release that carries this section.

- **A `CapabilityService.List` page token is refused, as `INVALID_ARGUMENT`,
  when it comes back with another `principal_kind`, `subject` or
  `dispositions`** than the page that handed it out, as one of the other
  `sort_order` already was. Start over from the first page when a filter
  changes.
- **limes migrations `015`–`017`** keep a revoked flag on each capability
  record: 015 adds the column, a change of the catalog that rewrites no row;
  016 marks the records revoked before it; 017 builds its indexes
  `CONCURRENTLY`. A revoke now also updates the rows of the records below the
  one revoked.

## v39.3.0, sdk/go/v0.108.0, sdk/python/v0.108.0 — an operation says how many objects it left behind

**Server:** the first release that carries this section.

A batch that runs to its end is `SUCCEEDED` whatever it could not do, so a
`done` operation could hold failures that only its response named.

- **`Operation.failed_count`** (admin 16, data 15) is how many objects the
  batch could not act on, each with its reason in the response's failures;
  0 for a clean batch and for any other operation.
- **The operations filter takes `failed_count` and `has_failures`**: failed,
  or a batch that left objects behind. `has_failures` is pushed into the
  query, so a list of them pages through them alone.
- **Migrations `096`–`097`** add the column, a change of the catalog alone,
  and count it for the batches that finished before it from their response.
- **A batch tries an object again when another write changed it** between
  its read and its write, up to three times on a fresh read, before it
  reports a version conflict.

## v39.3.0, sdk/go/v0.107.0, sdk/python/v0.107.0 — Get gives a capability its disposition

`CapabilityService.Get` sets `Capability.disposition` (12), by the same rules
as `List`: revoked — itself or through a revoked ancestor — over expired over
active. A capability stopped only through its parent has no `revocation` of
its own, so read `disposition`, not `revocation`, for whether it still works.
Additive: no action needed.

## v39.3.0, sdk/go/v0.106.0, sdk/python/v0.106.0 — a tenant's capabilities list without a principal

**Server:** the first release that carries this section; an older one still
requires `principal_kind` and `subject` and answers as before.

`CapabilityService.List` pages through a tenant's capabilities, read from
limes's record listing (limes v0.111.0, pgstore v0.31.0):

- **`principal_kind` and `subject` are optional filters.** A request with the
  tenant alone lists all of it.
- **`dispositions` (8)** lists the capabilities of any of active, expired and
  revoked, by the same rules as the platform's capability counts; revoked
  includes one stopped through a revoked ancestor. `include_expired` and
  `include_revoked` are deprecated: a request naming no dispositions lists the
  active ones and those the flags add, as before — except that an active
  capability under a revoked ancestor now counts as revoked, not active.
- **`sort_order` (9)**: `SORT_ORDER_DESC` lists newest first; unspecified is
  oldest first, as before. A page token holds the order it was handed out
  for, and one from before this release is refused as `INVALID_ARGUMENT`.
- **`Capability.disposition` (12)** is each listed capability's disposition;
  the other RPCs leave it unspecified.
- **limes migration `014`** adds the indexes the listing reads. It builds them
  without `CONCURRENTLY`, so on a large `limes.capabilities` the first start
  of this release holds writes to it until they are built.

## v39.3.0, sdk/go/v0.105.0, sdk/python/v0.105.0 — a collection says what it holds

`Collection.usage` (14) is what a collection holds now — its available
objects' count and bytes, and when the newest was stored — on `GetCollection`
and `ListCollections`; objects still uploading or in the trash are not in it.
Migration `095` adds the index it is read from, concurrently. The console's
collection lists show it. Additive: no action needed.

## v39.3.0, sdk/go/v0.104.0, sdk/python/v0.105.0 — an API token can be read by its name

`APITokenService.Get` reads one token's metadata by its resource name,
`tenants/{tenant}/apiTokens/{id}`, under the same authorisation as `List`.
The console uses it to name an audit entry's `apikey:<id>` actor. Additive: no
action needed.

## v39.3.0, sdk/go/v0.103.0, sdk/python/v0.104.0 — an audit entry records its request, not before and after

**Server:** v39.3.0 or later; so far released as v39.3.0-rc.1, so a v39.2.x server still answers as before.

`AuditLogEntry.before_json` and `after_json` were documented as the
resource's state before and after an action. Nothing recorded the state:
`before_json` was always empty, and `after_json` held what the action was
asked to do — an RPC's request with secrets redacted, an OAuth endpoint's, or
the storage event behind an ingest.

- **`request_json` (16) carries it**, and both old fields are deprecated and
  no longer set. Read `request_json` where you read `after_json`.
- **Migration `094`** renames `audit_log.after_json` to `request_json` and
  drops `before_json`; both are catalog changes only.
- **`ExportAuditLog`'s entries name it `request`**, in place of `before` and
  `after`.
- **The console's audit entry has a Request tab** in place of Changes and
  Snapshots, and the summary's request id is labelled *Request id*.

## sdk/python/v0.103.0 — the Python SDK has tags of its own

The Python SDK releases as `sdk/python/vX.Y.Z`, versioned by its own commits
and those to `proto/` and `sdk/testdata/`, rather than by the Go SDK's tag.
Both share `0.102.0`; from there each moves when its own code does, and the
numbers say nothing of each other: `sdk/go/v0.103.0` and `sdk/python/v0.104.0`
were cut from the same commit, and a Go and a Python release of one number need
not carry the same change. Move a
pin from `@sdk/go/vX.Y.Z#subdirectory=sdk/python` to
`@sdk/python/vX.Y.Z#subdirectory=sdk/python`. A pin to a Go tag keeps
installing what it pointed at, but no later Python release has one.

## v39.3.0, sdk/go/v0.102.0, sdk/python/v0.102.0 — the SDKs type the planes; refusals no longer name limes

The SDK changes are in these tags. The refusals' text is the server's:
**Server:** v39.3.0 or later; so far released as v39.3.0-rc.1, so a v39.2.x server still answers as before.

- **`Attenuation.Planes` takes `[]paladin.Plane`** (Go), and Python's
  `attenuate(planes=…)` takes `Plane` members. A plane's label — `PlaneData`,
  `"data"` — is not its bearer audience, `AudienceData` (`"paladin-data"`); a
  capability issued for the audience is refused as an audience mismatch.
  `Plane.Audience()` (Go) and `Plane.audience` (Python) map one to the other,
  and `PlaneNames` spells planes for `CapabilityServiceIssueRequest.audience`.
  Replace `[]string{"data"}` with `[]paladin.Plane{paladin.PlaneData}`.
- **`TokenOf`** (Go) and **`token_of`** (Python) return the token an Issue or
  Delegate answer carries, for a caller that presents the capability as
  issued; `CredentialOf` still prefers the Biscuit.
- **`UnlimitedCaveats(ops...)`** and **`ValidateIssueCaveats`** (Go),
  `unlimited_caveats` and `validate_issue_caveats` (Python): caveats with
  both ceilings set, and a check before the call of what Issue refuses in
  their shape — no operation, an operation the server does not know, a
  request or budget ceiling left unset. It checks no more than that: not the
  resources, where an empty `resource_prefixes` and `resource_uris` grant
  every resource of the tenant rather than none, nor anything Issue decides
  by the caller or the tenant. The unlimited budget is in the platform's
  currency (`capability.currency`); a capability that is charged in another
  unit sets `unlimited_budget.currency_code`, and one that is never charged
  is unaffected.
- **A `Credential` logs by name.** Go's `CredentialForm` writes `"token"` or
  `"biscuit"` through slog and encoding/json; `Credential` logs its form and
  `biscuit_status` and never its value. Python's `Credential` leaves the
  value out of its repr.
- **Refusals no longer begin with `limes: `.** `capability … not found` and
  `invalid caveats: …` read the same without the name of the server's
  capability library, from the server, both fakes and `Op.Validate`. A client
  matching on the old text matches on the rest of it, or better, on the
  error's reason.

The Go SDK still depends on limes, for `Attenuate` and `Op.Validate`; no
exported type of it names one, so a client never imports it.

## v39.3.0, sdk/go/v0.101.0 — the audit log sorts by client

**Server:** v39.3.0 or later; so far released as v39.3.0-rc.1, so a v39.2.x server still answers as before.

`ListAuditLog` takes `order_by: "user_agent"` (migration `093`); a call that
sent no User-Agent sorts as empty. The console's Client column sorts by it.
Additive: no action needed.

## v39.3.0, sdk/go/v0.100.0 — the audit log names the client a call came from

Migration `092` adds `audit_log.user_agent`, and `AuditLogEntry` gains
`user_agent`: the User-Agent the call arrived with, cut to 256 bytes. The
SDKs send their own name and version there, followed by the application's,
which it sets with `paladin.WithUserAgentSuffix` (Go) or `user_agent_suffix`
(Python). It is filterable and searchable, exported and mirrored, and the
console shows it as the Client column. Additive: no action needed.

## sdk/go/v0.97.0 — a capability has a Biscuit without share

limes v0.110 seals a Biscuit for any capability: a copy narrowed from it
allows no more than the token, which its bearer could hand on as it is, and a
copy with limits of its own is counted against `copy_ceiling`.

- `CapabilityService.Issue` and `Delegate` return `biscuit` whatever the
  capability's ops; only a key-bound capability (`KEY_BOUND`) and one not
  valid yet (`NOT_YET_VALID`) still come back without one.
- `BISCUIT_STATUS_NOT_SHAREABLE` is deprecated and never sent, and
  `require_biscuit` no longer refuses a capability for lacking `share`.
- `Delegate` still requires `share` on the parent.
- `paladin.CredentialOf` (Go) and `credential_of` (Python) say what to
  present for an issued capability: the Biscuit when it was issued, the token
  otherwise, with the form and the status. A client that only presents the
  capability should use them rather than read `biscuit`; `BiscuitOf` stays
  for one that must narrow it.
- Go's `paladintest` and Python's `paladin.testing` serve
  `CapabilityService` — `Issue`, `Delegate`, `Revoke`, `Get` — to the
  server's rules: a Biscuit unless key-bound or not
  yet valid, `InvalidArgument` for a bare `presign`, `require_biscuit` and
  `Delegate`'s `share` as the server answers them. A consumer's own fake of
  the service can go.
- The operations are typed. Go: `paladin.Op`, with `Attenuation.Ops []Op`,
  `paladin.OpNames(…)` for `CapabilityCaveats.ops`, and `Op.Validate`. Python:
  `paladin.Op`, a `StrEnum`, whose members `OP_GET` … `OP_OBJECT_TAG` now are;
  `attenuate` raises `ValueError` for an op that is no member.

## sdk/go/v0.96.0 — the SDKs need no limes

A client works with the Paladin SDK alone; limes is the server's.

- Go: `paladin.Attenuate(biscuit, paladin.Attenuation{…})` narrows a
  capability's Biscuit offline, in place of `limes.Attenuate`. Its ceilings
  are `MaxRequests` and `MaxBudgetNanos` (`*int64`), the plane list is
  `Planes`, and the key binding is `BindJKT`, as Python's `attenuate` names
  them; a token that is no Paladin Biscuit wraps `paladin.ErrInvalidArgument`.
- Both SDKs name every operation a capability can carry: Go's `paladin.OpGet`
  … `paladin.OpObjectTag`, Python's `OP_GET` … `OP_OBJECT_TAG`, in place of
  limes's `OpGet` and the rest. A client that imported limes for them drops
  the import.

## sdk/go/v0.95.0 — an Issue answer says why it carries no Biscuit

Since limes v0.109 a capability is sealed as a Biscuit only when its ops
include `share`, and `biscuit` came back empty with nothing else to say so: a
client that handed the empty field on looked authorized and was not.

- `CapabilityServiceIssueResponse.biscuit_status` names whether `biscuit` is
  set — `ISSUED` — or why not: `NOT_SHAREABLE`, `KEY_BOUND`,
  `NOT_YET_VALID`. Issue and Delegate both answer it.
- `require_biscuit` on `CapabilityServiceIssueRequest` and
  `CapabilityServiceDelegateRequest` refuses such a capability with
  `FailedPrecondition`, naming why, before anything is issued.
- The SDKs read it for you: Go's `paladin.BiscuitOf` returns an error
  wrapping `paladin.ErrNoBiscuit`, Python's `biscuit_of` raises
  `NoBiscuitError`. A client that needs the Biscuit should use one of them,
  or set `require_biscuit`, rather than read `biscuit` directly.

## v39.0.0, sdk/go/v0.93.0 — capabilities run on limes v0.109

The capability layer moves from limes v0.69.0 to v0.109.0 and pgstore from
v0.11.1 to v0.30.1. What an operator or a client sees:

- **Every capability is reissued.** A verifier accepts `limes-cap-v6+jwt`
  alone; a token issued before the upgrade is refused as invalid. Issue the
  capabilities in flight again once the release is deployed.
- **The data plane's own operations are namespaced.** `presign` is
  `object:presign` and `tag` is `object:tag`; `search` and `embed`, which no
  handler checked, are gone, and a caveat naming any of the four bare names is
  refused. limes defines only `get`, `put`, `list`, `delete`, `share` and
  `manage`.
- **A Biscuit needs `share`.** `CapabilityService.Issue` returns `biscuit`
  only for a capability whose ops include `share`, since a Biscuit is handed
  on offline; the rest get their token alone.
- **Biscuit copies have a quota.** `CapabilityCaveats.copy_ceiling` —
  `max_copies` or `unlimited_copies` — bounds how many copies that set limits
  of their own are counted, across the capability and every one delegated from
  it. Left unset it is unlimited on Issue, within the server's own bound per
  capability, and the parent's on Delegate.
- **`CapabilityPrincipal.parent_agent_id` (13) is `parent_run_id`**, the run
  of the agent a capability was delegated from, which the server sets on
  Delegate. **`Capability.generation` (10) is gone**: nothing read it.
- **A budget names its unit.** limes assumes none for an empty one: a ceiling
  that lets anything be spent is in the platform's currency on Issue, the
  parent's on Delegate, and the tenant's existing unit on a budget update. An
  amount on record in no unit is answered in `XXX`.
- **The database role matters.** pgstore's migrations 009–013 run with the
  migrate step and take EXECUTE on the `limes` schema's functions from every
  role but the runtime ones (`paladin_app`, `paladin_reaper`), which the step
  grants it to.

## sdk/go/v0.92.0 — BatchCopyObjects takes a key prefix, as it always ran

`BatchCopyObjectsRequest.destination_key_template` is now
`destination_key_prefix` (field 4). The field was documented as a CEL
expression over the source object, but the server always used it as a literal
prefix: a caller who sent `"backup/" + key` got that text, quotes and all, in
front of every copied key. The name now says what it does, an empty prefix
keeps each source's key, and the MCP tool `paladin_batch_copy` takes
`destination_key_prefix` too.

The wire number is unchanged, so a binary client that sent a plain prefix
keeps working; a JSON client, and any client that sent an expression, has to
change.

## v39.0.0 — the console names the storage origins it uploads to

The console's Content-Security-Policy allowed only its own origin, so the
browser refused every upload PUT and image preview on a presigned URL, which
points at a storage backend's `public_endpoint`. An upload still created its
record and then never finished.

Set the console chart's `storageOrigins` to those endpoints, as origins:

```yaml
# paladin-console.yaml
storageOrigins:
  - https://s3.example.com
```

The policy is now set at request time by the console's proxy rather than
baked into the image, so a change takes a rollout, not a rebuild. An entry
that is not a bare `http(s)` origin is refused by the chart.

## v38.1.0 — the OAuth endpoints answer an outage as a server error

- `/oauth/authorize`, `/oauth/token` and the token exchange answer
  `server_error` (HTTP 500, or the client's redirect with
  `error=server_error` once its redirect URI is known) when a store or the
  policy engine fails. Before, that read as `invalid_client`, wrong
  credentials, `access_denied` or `invalid_grant`. A client should retry a
  `server_error` rather than re-authorize.
- A code redeemed for a user who moved to another tenant since is refused
  with `invalid_grant`, as a refresh already was.

## v38.1.0 — a logout that could not end the session says so

- `AuthService.Revoke` answers `INTERNAL` when the session's refresh tokens
  could not be revoked, where it answered OK and left the session live. A
  client should treat it as not logged out and retry.

## v38.1.0 — idle self-registered OAuth clients are removed

- **Behaviour.** The worker now removes a client that registered itself
  (RFC 7591) once it is older than `worker.jobs.oauth_client_reap.max_age`
  (default `168h`) and holds no live grant and no redeemable authorization
  code. Seeded clients are never removed. Set
  `worker.jobs.oauth_client_reap.interval: 0` to keep every client.
- Migration 084 adds `oauth_clients.self_registered` and marks the clients
  dynamic registration created before it, by their `paladin-<UUIDv7>` id.
- `OAuthClientService.DeleteOAuthClient` removes a client with every grant
  issued to it, from the console's MCP access page. Platform admins only; a
  client in `auth.oauth.seed_clients` is refused.

## v38.0.0 — dynamic registration follows RFC 7591 and RFC 8252

- **Breaking, behaviour.** An `http` redirect URI is accepted only on a
  loopback host (`localhost`, `127.0.0.1`, `[::1]`), a native client's
  redirect, even with `http` in `auth.oauth.allowed_redirect_schemes`.
- `/oauth/register` reads RFC 7591's space-separated `scope` beside the
  older `scope_list`. A client naming no scope may ask for `paladin.read` and
  `paladin.write`, the user choosing at consent; one naming no audience gets
  `paladin-mcp` when the MCP server's resource URL is configured, else
  `paladin-data`. `audiences` is limited to `paladin-data`, `paladin-admin`
  and `paladin-mcp`.
- The response carries `client_id_issued_at`, `scope`, `grant_types`,
  `response_types` and `token_endpoint_auth_method`.

## v38.0.0 — the token exchange has its own rate limit

`auth.oauth.token_exchange_rate_limit_per_minute` (default 6000) caps the RFC
8693 exchange grant per client, apart from `token_rate_limit_per_minute`, which
keeps guarding the other grants. Every exchange the MCP server makes counts
against its one client, so the shared default of 60 refused new sessions past
about twenty a minute. A deployment that raised `token_rate_limit_per_minute`
for that reason can lower it again.

## v38.0.0 — a user can list and revoke their OAuth grants

`UserService` gains `ListOAuthGrants` and `RevokeOAuthGrant`, and the console
shows them as Connected applications on the profile and on a user's page. A
grant is a live family of OAuth refresh tokens; revoking it stops the client
refreshing at once, and an access token it holds expires within minutes. A user
manages their own grants and a tenant admin those of the tenant's users,
through built-in Cedar permits on the new `ReadOAuthGrants` and
`RevokeOAuthGrant` actions. Additive: no action needed.

## v38.0.0 — the audit log names the MCP server that relayed a call

Migration `083` adds `audit_log.relayed_by`, and `AuditLogEntry` gains
`relayed_by`: the OAuth client named in the `act` claim of an exchanged token
(ADR-0036), so a call an agent made through the MCP server reads as the user's,
via the MCP server. Empty for a direct call. The audit mirror event carries it
too. Additive: no action needed.

## v38.0.0 — the MCP server exchanges the caller's token

[ADR-0036](adr/0036-the-mcp-server-is-its-own-audience.md), behind
`mcp.oauth.exchange`.

- **Breaking, behaviour, once enabled.** Set `mcp.oauth.exchange.client_id`
  and its secret, matching a seed client with `token_exchange: true`, and the
  streamable-HTTP MCP server accepts `paladin-mcp` tokens only: a plane token,
  an API token and `X-Paladin-Token` with either are refused with 401. An
  agent authorizes for `mcp.oauth.resource_url`, and its client's
  `allowed_audiences` must list `paladin-mcp`.
- One session then reaches every plane; stdio is unchanged.
- Without `mcp.oauth.exchange` the MCP server behaves as before.

## v38.0.0 — the OAuth server issues paladin-mcp and exchanges it

[ADR-0036](adr/0036-the-mcp-server-is-its-own-audience.md), the
Authorization Server's half. The MCP server does not use it yet.

- **Breaking, behaviour.** `/oauth/authorize` applies the eligibility a console
  login does: a user without a role in the admin plane's list is refused
  `paladin-admin` with `invalid_target`, where it used to get the token and
  meet Cedar on every call.
- A client asking for `mcp.oauth.resource_url` as its `resource` is issued
  `paladin-mcp`, when its `allowed_audiences` list it.
- A seed client takes `client_secret` or `client_secret_ref`, stored hashed,
  and `token_exchange: true` lets it call the RFC 8693 grant. A confidential
  seed client without a secret, or a public one with one, now fails to load.
  The chart lets the resolver read each `client_secret_ref`.
- IAM serves `/.well-known/oauth-authorization-server` when
  `mcp.oauth.authorization_server.issuer` is set, and the chart routes it.

## v38.0.0 — an OAuth client writes only with `paladin.write`

[ADR-0035](adr/0035-an-oauth-grant-is-bound-and-its-scopes-enforced.md).

- **Breaking, behaviour.** An access token from `/oauth/token` carries the
  `client_id` and `scope` claims, and every plane refuses an OAuth client
  whose grant lacks `paladin.write` any RPC not marked `NO_SIDE_EFFECTS`, with
  `PERMISSION_DENIED`. An agent that writes asks for `paladin.write` and is
  authorized again. Console sessions, API tokens and capabilities are
  unaffected.
- Tenant policies see the grant as `context.oauth_client_id` and
  `context.oauth_scopes` on every call, not only on `AuthorizeOAuth`.

## v38.0.0 — an OAuth refresh token is bound to its grant

[ADR-0035](adr/0035-an-oauth-grant-is-bound-and-its-scopes-enforced.md).

- **Behaviour.** `/oauth/token` redeems a refresh token only for the
  client it was issued to, and re-issues the grant's own audience and scopes
  instead of `paladin-data` with none. A refresh token issued before migration
  082 records no grant and is refused with `invalid_grant`: each OAuth client
  authorizes once more.
- **Behaviour.** `AuthService.RefreshToken` and `ExchangeAudience`
  refuse a refresh token the OAuth Authorization Server issued, and
  `/oauth/token` refuses a console login's.

## v37.0.0 — an object list shows live objects unless asked for others

- **Breaking, behaviour.** `ListObjects` and `CountObjects` whose filter names
  no `state` leave trashed (`DELETED`) objects out; a collection's objects no
  longer list beside them what its trash lists. Ask for them by naming the
  state: `state == "DELETED"` for the trash, `state in ["AVAILABLE",
  "DELETED"]` for both. Migration 081 replaces `search_object_ids` with a
  signature that takes the choice.
- **`ListCollections` with an empty `parent`** lists every tenant's
  collections for a platform admin; anyone else still gets their own
  tenant's. Its page token now carries the tenant as well as the name, so a
  list across tenants pages without losing rows; a token issued before still
  resumes within its tenant.

## v36.0.0 — every bucket has a tenant owner, and sharing is granted

[ADR-0032](adr/0032-every-bucket-has-a-tenant-owner.md).

- **Breaking, API.** `CreateBucket` requires `owner_tenant_id`: without one it
  is `INVALID_ARGUMENT` with reason `BUCKET_OWNER_REQUIRED`. A pool for many
  tenants belongs to the platform tenant.
- **Breaking, behaviour.** A collection binds only to a bucket its tenant owns
  or holds a grant on; anything else is `PERMISSION_DENIED` with reason
  `BUCKET_NOT_GRANTED` (it used to be accepted for a bucket with no owner, and
  `INTERNAL` for another tenant's bucket). `EnsureTenantStorage` creates its
  bucket owned by the calling tenant and refuses an existing one the tenant
  may not bind to. `SetTenantDefaultBinding` refuses such a bucket too; a
  tenant created with a shared default binding is granted that bucket.
- **New RPCs.** `BucketService.GrantBucket`, `RevokeBucketGrant` (refused with
  `BUCKET_GRANT_IN_USE` while the tenant still has collections in the bucket)
  and `ListBucketGrants`. Moving a bucket to another owner leaves the previous
  owner a grant.
- **Consumers that create a bucket for several of their tenants** through
  `CreateBucket` name its owner and call `GrantBucket` for each tenant they
  provision. One that provisions through `EnsureTenantStorage` needs nothing.
- **Migration 080** gives every ownerless bucket an owner: the one tenant using
  it, or the platform tenant with a grant for each tenant that uses it. The
  platform tenant is found by the bootstrap's default slug, `platform`; a
  deployment that set another `bootstrap.admin.tenant_slug` and still has
  ownerless buckets used by several tenants, or by none, stops the migration
  with a message naming what to do — set their owners first, or rename the
  tenant. `buckets.owner_tenant_id` becomes `NOT NULL`.
- **Stats.** `BucketStats.shared` counts the buckets granted to another
  tenant, and `tenant_owned` the rest.

## v35.0.0, sdk/go/v0.74.0 — a failed object is deleted; FAILED leaves the contract

- **Breaking, API.** `ObjectState.OBJECT_STATE_FAILED` (3) is removed and
  reserved. An object that cannot become available — its upload URL expired
  with nothing at its path, its bytes broke its registration, its copy failed,
  its multipart upload was aborted — is deleted, so a later `GetObject` is
  `NOT_FOUND`, and its key is free for a retry: an upload at that key used to
  be refused with `ALREADY_EXISTS` until someone deleted the failed object. A
  filter naming `state == "FAILED"` is refused as an unknown value.
- **Behaviour.** The reason is logged (`object failed and was discarded`) and
  counted in `paladin_object_failures_total{reason}`.
- **Migration 079** deletes the objects kept as FAILED and drops the label from
  `object_state`, which rewrites `objects` under an exclusive lock. Replicas of
  the previous release still running during the rollout can fail queries on
  `objects` with `cache lookup failed for type` until they are replaced.
- **SDKs.** The fake servers' `MarkFailed` / `mark_failed` are `FailUpload` /
  `fail_upload`, and delete the pending object.

## v34.6.0 — every data-plane write is audited

- **Behaviour, audit.** The data plane records every write in the trail of
  the tenant it acted on: a tenant's own agents and users, not only a platform
  admin acting in it. `DownloadObject`, `PresignDownload` and `PresignPart`
  only issue a URL and are not recorded.
- **Operations.** `audit_log` grows with object traffic, about 1.5 KB per
  object uploaded in one piece; size `housekeeping.audit_log_ttl` for it
  (`backend/docs/ops-housekeeping.md`). Each write pays one more synchronous
  insert, about 1.7 ms on the dev cluster.

## v34.5.2 — capabilities run on limes v0.64.0 and pgstore v0.9.0

- **Behaviour, stats.** The platform stats count capability records through
  pgstore's census instead of its tables. A record below a revoked ancestor
  now counts as revoked rather than active or expired, since the verifier
  refuses it, and the capabilities-expiring drill-down sums to that count.
- **Behaviour, admin.** A write to the capability stores under a platform-wide
  read is refused with `CodeInternal` (pgstore's `ErrScopeMismatch`); before,
  housekeeping writes under it changed nothing and reported success.

## v34.5.0 — billing reads the charges ledger through pgstore

- **Behaviour, billing.** `GetTenantSummary` and `GetTenantTimeSeries` read
  the ledger through pgstore's `Ledger` instead of its table. Amounts are net
  of refunds. The total, the charge count, the top lists and the series are
  all in the unit most of the period's charges are in; a mixed-unit tenant
  used to have every unit summed into one figure. Week buckets start on
  Monday 00:00 UTC, as before.

## v34.4.0 — capabilities run on limes v0.61.0 and pgstore v0.7.0

- **Behaviour, tenants.** `PurgeTenant` erases the tenant through pgstore
  (`EraseTenant`), in the transaction that removes the tenant row: every
  capability of the tenant is revoked, and its counters, holds, charges and
  budget are deleted. A capability that has not been expired for
  `limes.MinPurgeRetention` stays on record, revoked, until the capability
  purger removes it, so its token is refused rather than unknown.
- **Behaviour, admin.** A platform-wide read of the capability stores reads
  only; the capability purger alone writes across tenants. A capability store
  call scoped to another tenant than the one its request names fails with
  `CodeInternal` — a wiring fault in the server — where it used to read as
  `NotFound` or `InvalidArgument`.
- **Deploy.** The migrate step grants the `limes` schema to `paladin_app` and
  `paladin_reaper` after Goose has run, through pgstore. Migration `077` drops
  the `capability_revoked` triggers; revocations now reach every replica on
  pgstore's `limes_revocations` channel. Readiness gains a critical
  `postgres-limes-schema` component, which fails while the `limes` schema is
  behind the one the build queries.

## v34.0.0 — capabilities are stored by limes/pgstore

- **Breaking, data.** Capabilities, their revocations and counters, budget
  holds, the charges ledger and tenant budgets move to the `limes` schema,
  kept by limes/pgstore. Migration `076` drops the old tables and carries
  nothing over: every capability is refused after the upgrade, every tenant
  budget is gone and billing starts empty. Issue capabilities again and set
  tenant budgets again.
- **Breaking, deploy.** The migrate step creates the `limes` schema before
  Goose runs, so the migrate role must be allowed to create a schema in the
  database (`CREATE` on it, as the database owner has).
- **Behaviour, tenants.** `PurgeTenant` deletes the tenant's capabilities,
  budget and charges with it; a tenant that has been charged no longer has
  to keep its row for the ledger.

## v33.3.0 — capabilities run on limes v0.57.0

- **Behaviour, delegation.** `CapabilityService.Delegate` refuses a child
  that would have more than 64 ancestors with `FAILED_PRECONDITION`. The
  store also refuses a child in another tenant than its parent; `Delegate`
  never asks for one, since it narrows the presented capability in its own
  tenant.

## v33.2.0, sdk/go/v0.72.0 — the platform's currency is a setting

A budget or a capability that named no currency used to be in USD: limes'
DefaultUnitCode, which no deployment chose. `capability.currency` (ISO 4217)
now says what an unnamed unit means — a root capability's budget, a tenant's
first budget, an empty billing summary. Unstated it is `XXX`, no currency:
amounts are credits, shown without a symbol. A delegate that names no
currency counts in its parent's.

- The console reads the setting through the new
  `BillingService.GetBillingSettings` and shows it in the budget and
  capability forms. Left alone, those forms send no currency and the server
  applies its own, instead of the `XXX` they used to send.
- A `google.type.Money` that names no currency is no longer USD on the way
  in; its unit is resolved as above.
- Records written before units existed still read as USD: that is what they
  were written in.
- Changing the setting on a deployment with history: a tenant whose budget
  row is in one currency refuses charges from a capability issued in
  another — `FAILED_PRECONDITION`, counted as a unit mismatch in
  `paladin_capability_charges_total`. Set that tenant's budget in the new
  currency, or issue its capabilities in the old one explicitly.

## v33.0.3 — a reissued batch finishes its first run's work

A permanent delete now leaves a tombstone (`erased_objects`, migration 074):
the object's id and collection, written by the statement that removes the
row. A batch permanent delete reissued after its worker died used to report
everything its first run had erased as `not found` — the same answer as an id
that never existed. It now counts those under `already_applied`. Tombstones
are kept as long as terminal operations are
(`worker.jobs.housekeeping.operations_ttl`) and purged by the same job.

A reissued batch copy also finishes what its first run left half done. A copy
cut off between creating its destination row and promoting it left that row
PENDING, and the reissue reported the key as "a write in progress" until the
row's presign deadline passed. Rows a batch copy creates now record the
operation that created them (`objects.created_by_operation`, migration 075);
a reissue adopts a PENDING row whose creator is no longer running and was made
for an object of the same size and type, and copies into it.

## v33.0.2, sdk/go/v0.71.1 — an operation's metadata is its progress

`Operation.metadata` now carries only the operation's progress: a `Struct` of
the latest `{processed, total}` the worker reported, absent until its first
report. Before its first report it used to carry the executor's arguments —
the request as the worker received it — and the runner then overwrote them
with progress, so what a client saw there depended on timing. The arguments
are no longer returned; a client that read them should keep its own request.

Migration 073 gives progress its own column, so the arguments survive the
whole operation, a reclaim after a lost worker included. Rows whose stored
metadata was already a progress snapshot have it moved to the new column.

## v33.0.1 — a reissued batch counts the work already done

A batch operation whose worker died ends FAILED with `WORKER_LOST`, and the
recovery is to issue the same batch again. That second run used to report
everything the first one had applied as a failure: `duplicate key` for a copy,
a conflict for a soft delete, `not found` for a restore. Now the copy,
soft-delete and restore executors count those items as succeeded, and the
response says how many under a new `already_applied` field (included in
`succeeded`, omitted when zero). A copy counts only when the destination holds
the source's etag, size and checksum; any other object at that key is still a
failure, named as such.

## v33.0.0, sdk/go/v0.71.0 — an API token rate limit of 0 is a cap

- **Breaking, API tokens.** `APITokenServiceCreateRequest` and `APIToken`
  carry the rate limit as a `rate_limit` oneof: `rate_limit_rpm`, where 0
  admits no request, or `unlimited_rate`. `Create` refuses a request that
  sets neither with `INVALID_ARGUMENT`. `GetUsage.limit_rpm` is absent for a
  token with no cap.
- **Migration 072.** `api_tokens.rate_limit_rpm` is nullable; every 0 stored
  under the old reading becomes NULL.

## v33.0.0, sdk/go/v0.71.0 — tenants past their trash retention are surfaced

- **API, additive.** The `ListTenants` filter gains `purge_eligible`: trashed,
  with `admin.tenants.trash_retention` lapsed. It is pushed down to SQL.
- **Metrics.** `paladin_tenants_past_trash_retention` counts those tenants,
  sampled by the worker every housekeeping interval.
- **Console.** The dashboard says when there are any, and links to Trash.

## v32.0.0, sdk/go/v0.70.0 — a quota cap of 0 is a cap

- **Breaking, quotas.** `Quota.max_total_bytes`, `max_object_count`,
  `max_bytes_per_day` and `max_objects_per_day` are `optional`: a cap that is
  set is a limit, where 0 allows nothing, and an absent one is no cap.
  `SetQuota` now honours `update_mask`: a named cap takes the request's value,
  a named cap the request leaves absent is lifted, and an unnamed one keeps
  its value. A mask that names nothing, or anything but a cap, is refused with
  `INVALID_ARGUMENT`.
- **MCP.** `paladin_set_quota` reads 0 as a cap of nothing and takes `lift`,
  a list of the caps to remove.
- **Migration 070.** Quota caps are nullable; every 0 stored under the old
  reading becomes NULL.

## v31.0.0, sdk/go/v0.69.0 — a tenant budget of 0 is a cap

- **Breaking, tenant budgets.** `TenantBudget`, `TenantBudgetServiceSetRequest`
  and `GetTenantSummaryResponse` carry the cap as a `budget_ceiling` oneof:
  `max_budget`, where a zero amount allows no spend, or `unlimited_budget`.
  `Set` refuses a request that sets neither with `INVALID_ARGUMENT`; an
  `unlimited_budget` with no `currency_code` keeps the tenant's unit. A
  summary for a tenant with no budget row sets neither.
- **Breaking, capabilities.** `CapabilityUnlimitedBudget` is now
  `UnlimitedBudget`, shared by every budget ceiling. The wire and JSON forms
  are unchanged.

## v29.0.0 — capabilities run on limes v0.53.2

- **Breaking, capability tokens.** Capabilities are JWTs with
  `typ: limes-cap-v4+jwt`; every capability issued before the upgrade is
  refused, Biscuit copies included. Issue new ones.
- **Breaking, delegation.** `CapabilityService.Delegate` narrows only the
  capability the caller presents in `X-Paladin-Capability`, and only one
  issued with the `share` operation; delegating from a capability named by
  id alone is refused with `FAILED_PRECONDITION`. Issue a capability that is
  to be delegated with `share` in its ops.
- **Behaviour, capabilities.** A key-bound capability, and one whose
  `not_before` is still ahead, is issued without a Biscuit form: sealing one
  needs a proof of its holder's key, or a capability already valid.
- **API, additive.** `ErrorReason` gains `CAPABILITY_INVALID_TOKEN`,
  `CAPABILITY_BISCUIT_ATTENUATION`, `CAPABILITY_SOURCE_IP_NOT_ALLOWED`,
  `CAPABILITY_NO_CREDENTIALS`, `CAPABILITY_NONCE_REQUIRED` and
  `CAPABILITY_AUTH_SCHEME_MISMATCH`. The first three replace
  `CAPABILITY_INVALID_SIGNATURE`, `CAPABILITY_INVALID_BISCUIT` and
  `CAPABILITY_SOURCE_NOT_ALLOWED`, which are no longer sent.
- **Breaking, capability ceilings.** `CapabilityCaveats` spells each ceiling
  explicitly: `max_requests` (now `int64`, in the `request_ceiling` oneof) or
  `unlimited_requests`, and `max_budget` (in `budget_ceiling`) or
  `unlimited_budget`, whose `currency_code` is the unit charges are in. 0 is
  a limit that allows nothing. `Issue` refuses caveats that set neither arm
  of a ceiling with `INVALID_ARGUMENT`; `Delegate` keeps the parent's ceiling
  for one left unset. A capability read back carries one arm of each.
  `CapabilityBiscuitCopyUsage.max_requests` and `max_budget` are absent when
  the copy set no limit on that axis, and 0 when it froze it. The store keeps
  "none" as `NULL`; migration 066 rewrites the rows written when 0 meant none.
  A tenant's budget still reads 0 as none.
- **Breaking, configuration.** `capability.charge_per_request_unit` is gone:
  every charge is in its capability's own unit. `capability.verifier_leeway`
  above 5m and `worker.jobs.capability.expired_for` below 6m are refused at
  load.
- **Behaviour, housekeeping.** The capability purger removes expired
  capability records, with their revocations, after `expired_for`; the
  charges ledger keeps naming them. A cost reported for a capability purged
  since is refused.
- **Behaviour, DPoP.** Each capability, rather than each key, holds at most
  1 000 live proof ids.
- **Migrations 066–068.** Explicit ceilings; the meter's tables no longer
  reference `capability_records`, and charges and holds keep their ancestors;
  `dpop_seen_proofs` is recreated, keyed per holder.

## v28.0.0, sdk/go/v0.64.0 — lifecycle transitions are refused

- **Breaking, admin API.** `SetLifecycleRules` refuses a rule whose action is
  a transition with `INVALID_ARGUMENT`. Transitions were stored and never
  applied: no supported backend has storage classes to move objects to. A
  bucket that holds one keeps it, unapplied, until the rules are written
  again without it; the console marks it and offers only its deletion.

## v27.8.0, sdk/go/v0.63.0 — objects deleted from the bucket go to the trash

- **Ingest.** A delete event from the storage backend moves the object to
  the trash once a HEAD where its row places it finds nothing; it used to be
  logged and ignored. The ingest role now HEADs the backends, so its
  NetworkPolicy gains egress to `networkPolicies.storage.namespace`.
- **API, additive.** `RestoreObject` refuses an object whose bytes are gone
  with `FAILED_PRECONDITION` and the new reason `OBJECT_BYTES_MISSING`, and
  answers `UNAVAILABLE` when the backend cannot be reached.

## v27.8.0, sdk/go/v0.63.0 — the Python SDK supports Python 3.15

- **Python SDK.** CPython 3.15 is tested beside 3.13 and 3.14;
  `requires-python` stays `>=3.13`. `biscuit-python` has no 3.15 wheel, so
  the `biscuit` extra builds from source there, as it does on 3.14.

## v27.7.0 — the MCP bridge forwards key-bound capabilities

- **Configuration.** `mcp.dpop_key` / `mcp.dpop_key_secret` give the bridge a
  DPoP key (PEM PKCS#8, Ed25519 or P-256). Every bridge replica must hold the
  same one: give it as `dpop_key_secret` and add the Secret's name to
  `rbac.secretReader.secretNames`. Unset, nothing changes.
- **Agents.** To use a key-bound capability through MCP, delegate it to the
  thumbprint `paladin_get_bridge_key` returns and pass the child to the bridge.

## v27.5.0, sdk/go/v0.62.0 — DPoP server nonces

- **Configuration.** `capability.dpop_nonce` (off by default) makes a
  key-bound capability's proof carry a nonce the server issued (RFC 9449 §8),
  so a captured proof is usable for `lifetime` at most. Every replica must
  share the key: give it as `key_secret` and add the Secret's name to
  `rbac.secretReader.secretNames`; outside `local`, `dev`, `test` and `ci` a
  missing key refuses to start.
- **Clients.** The Go and Python SDKs keep the nonce each response brings and
  answer a `use_dpop_nonce` challenge by resending the call once. Turn nonces
  on only once every client holding a key-bound capability runs an SDK of this
  release: an older one is refused.

## v27.3.0 — DPoP under its own scheme, signed Ed25519

- **Behaviour, capabilities.** A key-bound capability may be sent as
  `Authorization: DPoP <token>`, RFC 9449's scheme; under it, a capability
  that is not key-bound is refused. `X-Paladin-Capability` and
  `Authorization: Capability` work as before.
- **SDKs.** Both sign DPoP proofs `Ed25519`, the name RFC 9864 gives the
  algorithm. The server still reads `EdDSA` from older SDKs.

## v27.2.0 — a capability's unit is any ISO 4217 code

**Behaviour and console.** Tenant budgets and capabilities take any ISO 4217
code; a code ISO 4217 does not define is refused. The console's unit pickers
offer every currency, then `XXX` for metering that is not money.

## v27.0.0 — capabilities run on limes v0.7.0

- **Breaking, capability tokens.** Capabilities are JWTs with
  `typ: limes-cap-v3+jwt` and `alg: Ed25519`; every capability issued before
  the upgrade is refused, Biscuit copies included. Issue new ones. A
  key-bound capability is refused without a valid DPoP proof by the verifier
  itself; the SDKs' proofs keep working.
- **Behaviour, metering.** A counter keeps one unit: a charge or hold in
  another currency, and re-denominating a tenant that still counts spend or
  holds, answer `ErrUnitCodeMismatch`. The same `external_ref` for a different
  amount is `ErrExternalRefConflict`, not a replay. Refunding a charge from a
  tenant period since reset leaves the new period's spend alone. Deleting a
  capability releases its holds. A tenant budget the runtime created is at
  version 0 until a ceiling is set.
- **Behaviour, DPoP.** A proof's method is compared exactly, and each key
  holds at most 1 000 live proof ids: past that, its new proofs are refused as
  replays, and only its.
- **Migrations 057–060.** Capability ceilings move into columns of
  `capability_records`, and the stored caveats and principals are rewritten
  into limes v0.4.0's JSON, which an old row no longer decodes as. A signing
  key read without a configured `kid` is published under its RFC 7638
  thumbprint. DPoP proof ids move to `dpop_seen_proofs`, keyed by the proof
  key's thumbprint.

## v26.1.3 — an API token for the admin plane needs roles

**Behaviour, admin API.** `APITokenService.Create` refuses a token whose
audience names `admin` and that carries no roles, with `INVALID_ARGUMENT`. The
admin plane admits an API token only when it carries roles, so such a token
could never authenticate there. Tokens minted before keep working wherever they
already did; the console no longer offers `admin` as a plane, since it cannot
grant roles.

## sdk/go/v0.58.0 — the Python SDK requires Python 3.13

- **Breaking, Python SDK.** `requires-python` is `>=3.13`; 3.10, 3.11 and
  3.12 are no longer installable or tested. `pyqwest` 0.12, which the SDK now
  requires, dropped 3.10 itself. A worker on an older Python stays on the last
  SDK release that supported it, or moves to 3.13 or 3.14.

## v26.0.0, sdk/go/v0.57.0 — the capability primitive is limes

The capability module moved out of this repository to
[limes](https://github.com/oleg-tkachuk/limes) (`github.com/oleg-tkachuk/limes`,
package `limes`), and its wire format dropped the `paladin_` prefix with it.

- **Breaking, capability tokens.** Every token issued before this release is
  refused after it: the JWT `typ` is `limes-cap+jwt`, the claims are
  `limes_principal`, `limes_caveats`, `limes_parent_id`, `limes_gen` and
  `limes_bsk`, and the Biscuit facts are `limes_op`, `limes_resource_prefix`,
  `limes_resource_uri`, `limes_plane`, `limes_expires`, `limes_bind`,
  `limes_max_requests` and `limes_max_budget_nanos`. The signing key is
  unchanged; issue capabilities again.
- **Breaking, Python SDK.** `attenuate` writes the `limes_*` facts, so an SDK
  of this release narrows only tokens a server of this release issued, and
  the other way round.
- **Go SDK.** Attenuate Biscuits with `limes.Attenuate` from
  `github.com/oleg-tkachuk/limes`; `github.com/oleg-tkachuk/paladin/capability`
  is no longer released (the last tag is `capability/v0.17.1`).
- **Metrics.** The primitive's own instruments are `limes.charge.amount`,
  `limes.charge.decisions`, `limes.charge.current_spend`,
  `limes.request.bumps`, `limes.refund.amount` and
  `limes.reservation.decisions` (`limes_*` in Prometheus). Under their old
  `paladin.capability.*` names the charge histogram normalised to the same
  Prometheus name as Paladin's own `paladin_capability_charge_amount`; it no
  longer does. Paladin's `paladin_capability_charges_total`,
  `paladin_capability_charge_amount` and the `paladin.capability.charged`
  event are unchanged.
- Error text from the primitive starts with `limes:` rather than
  `capability:`; match errors with `errors.Is`, as before.

## v25.5.0 — the compose stack runs Postgres 18

`backend/deploy/docker-compose.yaml` and the e2e stack move from Postgres 16 to
18.6, the version the test suites and the reference cluster run. A major
cannot read the previous major's data directory, and Postgres 18's image keeps
its data under `/var/lib/postgresql/18/docker`, so the `paladin_pg_data`
volume is now mounted at `/var/lib/postgresql`. An existing local volume
starts empty under 18 with the 16 data left beside it; the local stack's data
is disposable, so drop the volume and let the stack recreate it:

```
docker compose -f backend/deploy/docker-compose.yaml down -v
```

A deployment that keeps its data moves majors with `pg_upgrade`, or, on
CloudNativePG, a major version upgrade of the cluster.

## v25.0.0, sdk/go/v0.53.0 — the Go SDK and the server run on connect-go v2

- The Go SDK depends on `connectrpc.com/connect/v2` instead of
  `connectrpc.com/connect`. Generated clients take and return plain messages:
  `client.GetObject(ctx, &datav1.GetObjectRequest{…})`, no
  `connect.NewRequest`, no `.Msg`.
- A generated client is built from `(*paladin.Client).Connect()`:
  `paladinadminv1connect.NewTenantServiceClient(c.Connect())`.
  `HTTPClient()` and `ClientOptions()` are gone.
- `WithClientOptions` is `WithTransportOptions`, taking `connecthttp` options
  (`connecthttp.WithGRPC()`, `connecthttp.WithSendGzip()`). Interceptors of your
  own — otelconnect's, say — go in `WithInterceptors`, as
  `connect.ClientInterceptor`s: `otelconnect.NewClientInterceptor()`.
- Request headers are set, and response headers read, through the call's
  `connect.CallInfo`: `ctx, info := connect.NewClientContext(ctx)`.
- A client reads responses up to `paladin.MaxResponseBytes` (16 MiB), the
  largest the server sends; connect-go v2 alone would stop at 4 MiB.
- On the wire nothing changes: a client on connect-go v1, or any other Connect
  or gRPC client, keeps working against the server.
- A method a plane does not serve, on a service it does, is answered with a
  Connect error, code `unimplemented` (HTTP 501), where it used to get a bare
  `404 page not found`. As before, it is answered ahead of the plane's
  interceptors, so a caller without credentials gets the same answer. An
  unknown service is answered `Unimplemented` as before.

## v24.0.0, sdk/go/v0.52.0 — money is exact: nanos in the core, `google.type.Money` on the wire

Amounts were `float64` in the capability module, so spend drifted — 0.1 then
0.2 was refused under a ceiling of 0.3 — and the API carried micros, so a
cost below a millionth rounded away. Every amount is now counted exactly, to
the nano (a billionth of the unit), and nothing on the client's side needs
summing apart or correcting.

- **Breaking, capability module.** Every amount is `capability.Nanos`
  (`int64` billionths) instead of `float64`: request, receipt, usage, budget
  and caveat fields alike, and `Meter.Refund` returns `Nanos`. Write one with
  `ParseAmount`/`MustParseAmount("0.35")`, or `AmountFromFloat` for a price
  that arrives as a float; `MicrosPerUnit`, `MaxMicros`, `AmountToMicros` and
  `MicrosToAmount` are gone. `CopyCeiling.MaxBudgetMicros` and
  `Attenuation.MaxBudgetMicros` are `MaxBudget Nanos`. An untyped integer
  constant still compiles but now means nanos: `Amount: 5` is five
  billionths, so convert literals with `MustParseAmount`. A token's budget is
  still a JSON number of units, so issued tokens verify unchanged.
- **Breaking, unit codes.** Unit codes are ISO 4217: USD, EUR, UAH, GBP, and
  XXX — ISO 4217's code for "no currency" — for a budget that is not money.
  `UNIT`, the name XXX replaces, is refused everywhere: in tokens, records,
  requests and `capability.charge_per_request_unit`. Reissue a capability
  that carries it.
- **Breaking, Biscuit.** A copy's budget is the attenuation fact
  `paladin_max_budget_nanos`; `paladin_max_budget_micros` is no longer part
  of the vocabulary, and a copy carrying it is refused. The Python SDK's
  `attenuate` takes `max_budget_nanos`. Attenuate such a copy again.
- **Breaking, API.** Every `*_micros` field and the `unit_code` beside it are
  replaced by a `google.type.Money` that carries both, exact to the nano:
  `CapabilityCaveats.max_budget`, `CapabilityServiceGetUsageResponse.spent`,
  `CapabilityBiscuitCopyUsage.max_budget`/`spent`/`reserved`,
  `TenantBudget.max_budget`/`spent`, `TenantBudgetServiceSetRequest.max_budget`,
  `GetTenantSummaryResponse.total`/`max_budget`, and `spent` on `TopEntry`
  and `TimeBucket`. The old numbers and names are reserved, and a binary
  request that still sends one is refused rather than read as unlimited. A
  zero `max_budget` is no budget in its currency; an absent one is no budget
  in USD, and on `TenantBudgetService.Set` lifts the cap and keeps the unit.
- **Breaking, events.** `paladin.capability.charged` carries `amount`, in the
  CloudEvents envelope's `data`, as a Money object —
  `{"currency_code": "USD", "units": "1", "nanos": 500000000}`,
  `units` a string as in the proto JSON mapping — in place of the float
  `amount`, `amount_micros` and `unit_code`. A subscription filter on the
  old keys matches nothing.
- **Database.** Migrations 055 and 056 widen every money column to nine
  decimals — a catalog change, not a rewrite — bounded at
  `capability.MaxNanos` by a CHECK, and rename
  `capability_reservations.copy_max_budget_micros` to `copy_max_budget_nanos`
  with its values in nanos.
- **Configuration.** `capability.charge_per_request_amount` is read exactly,
  to nine decimals, and refuses a negative value.

## v23.0.1 — a Biscuit copy with limits cannot delegate

**Behaviour, capability module.** `Issuer.Delegate` refuses a `Parent` that
carries `Copies` — a Biscuit copy with limits of its own — with
`ErrDelegationTooWide`. A child counts against the capability, never the copy,
so delegating let a copy shed its limits; a consumer that did not refuse it
itself was open to that. Paladin's delegation endpoint already refused it.

**Behaviour, capability module.** `NewRemoteJWKSResolver` refuses intervals
that do not nest, `MinRefreshInterval ≤ RefreshInterval ≤ MaxStale`, after
applying the defaults. A `MaxStale` below `RefreshInterval` made the resolver
fail closed with no fetch having failed.

## v23.0.0, sdk/go/v0.51.0 — the capability module's API, made uniform

**Breaking, capability module.** Every input is a `…Request` and every read
names what it reads. Renamed, with no change in behaviour:

| Before | After |
|---|---|
| `RevokeArgs`, `RevokeBiscuitArgs` | `RevokeRequest`, `RevokeBiscuitRequest` |
| `ListByPrincipalArgs` (field `PrincipalT`) | `ListByPrincipalRequest` (field `PrincipalType`) |
| `SetTenantBudgetArgs`, `ListTenantBudgetsArgs` | `SetTenantBudgetRequest`, `ListTenantBudgetsRequest` |
| `Meter.BumpRequest(RequestBump)` | `Meter.Bump(BumpRequest)` |
| `Meter.Get` | `Meter.GetUsage` |
| `ValidateOverrun(p)` | `p.Validate()` |

The metric names are unchanged.

A `Capability` now crosses the API by value: `Store.Get`, `Verifier.Verify`,
`Issuer.Issue`, `Issuer.Delegate` and `Decode` return one, and
`Issuer.Biscuit` and `DPoPVerifier.Check` take one, where each used a pointer.

`CacheOption` now configures both revocation caches, so it is built only by
`WithCacheClock` and `WithMaxEntries`; an option written against
`*CachedRevocationChecker` no longer compiles. `CachedBiscuitRevocationChecker`
gains `Sweep`. `WithMetering` returns a store that implements
`CopyUsageReader` exactly when the store it wraps does — assert the interface
on its result rather than reaching past it.

What the stores write can now be read back. `Store.GetRecord` returns a
capability with the principal that issued it and its own revocation entry;
`BiscuitRevocationStore.GetBiscuitRevocation` returns a revoked copy's entry;
`Meter.GetCharge` reads a charge by the id `Refund` takes. All three are new
interface methods, so a store of your own must add them. So are
`Meter.GetReservation` and `Meter.ListReservations`, and `Reserve` now returns
the whole hold, which both read back the same way. Migration `054` adds
`capability_records.issued_by`; a capability recorded before it reads back
with the issuer's subject alone. `memstore.Store.IssuedBy` is gone — use
`GetRecord`.

`ListTenantBudgets` pages like `ListByPrincipal`: it takes a `Cursor` and
returns the next one, and `TenantBudgetService.Summarize` carries them as
`page_token` / `next_page_token`. Its order is now utilisation, unclamped,
then tenant id — the tenant furthest past its ceiling leads, and ties no
longer fall to the slug.

`CapabilityService.Get` returns one capability as it is on record — who asked
for it and its own revocation, if any — and the console's capability details
show both. `CapabilityServiceRevokeResponse` no longer promises a count of the
descendants a cascade revoked.

`capability/storetest` checks a `Store` against the contract, which now says
what it left open: an id already on record is `ErrAlreadyExists`, revoking an
unknown id is `ErrNotFound`, `PurgeExpired` drops revocation entries and never
records, and `ListByPrincipal` takes the whole principal and pages in id order
(`PageLimit`). `memstore` follows it: it used to accept a duplicate, revoke an
unknown id, delete expired records, list without paging, and cascade a
revocation down from capabilities revoked earlier as well as the one named.

## v22.0.0, sdk/go/v0.50.0 — capability refusals carry a reason; costs reported later

- A refused capability now carries a `google.rpc.ErrorInfo` in the `paladin`
  domain, with a reason from the new `ERROR_REASON_CAPABILITY_*` values:
  expired, revoked, op not allowed, budget exceeded and the rest. The Connect
  codes are unchanged. The comments on `ErrorReason` say which refusals are
  permanent — the same request with the same capability will never pass — so
  a client can stop instead of retrying.
- The capability module: `CheckRequest.Effect` declares what a consumer-defined
  operation does to state; `ReasonOf` and `Reason.Permanent` name a refusal;
  `ChargeRequest.ExternalRef` makes a charge idempotent, and `Overrun:
  OverrunRecord` records a cost already incurred past a ceiling.
- **Breaking, capability module:** settling a reservation that is already
  settled returns that charge with `Replayed` set, where it returned
  `ErrReservationNotFound`. A released or expired reservation still returns it.
- **Breaking, capability module:** `Meter` gains `ChargeByRef`. A `Meter` of
  your own must also honour `ChargeRequest.ExternalRef` and `Overrun`, and
  `SettleRequest.Overrun`; run `capability/metertest` from its tests to check
  that it does.
- Migrations `051`–`053` add `external_ref`, `reservation_id` and `overrun` to
  `charges`, with two unique partial indexes built concurrently.

## sdk/go/v0.47.0 — the Python SDK runs on connectrpc

- The Python SDK depends on `connectrpc` 0.12 (connect-python's successor)
  instead of `connect-python` 0.9. Messages stay `google.protobuf`: the stubs
  are generated with the plugin's `protobuf=google` option.
- An interceptor of your own reads `RequestContext` and `ResponseMetadata`
  fields as properties: `ctx.request_headers`, `ctx.method`, `ctx.timeout_ms`,
  `meta.headers` — no call.
- `ConnectError.details` are connectrpc `ErrorDetail`s rather than
  `google.protobuf.Any`. Read one with `paladin.unpack_detail(detail,
  error_details_pb2.ErrorInfo)`; attach one with `paladin.error_detail(msg)`.
- `proto_json=True` is gone from the client options: pass
  `codec=connectrpc.compat.google_protobuf_json_codec()`. `protocol`,
  `read_max_bytes` and the compression options reach every generated client
  through `transport` as before.
- `connectrpc_otel.OpenTelemetryInterceptor(client=True)` now works in
  `interceptors`, and traces each RPC.

## v21.0.0, sdk/go/v0.48.0 — Paladin registers only the buckets it means to manage

- `CreateBucket` with `provision_on_backend` refuses a bucket the backend
  already holds (`ALREADY_EXISTS`, `BUCKET_EXISTS_ON_BACKEND`); register an
  existing bucket with `provision_on_backend` false, which in turn refuses one
  the backend does not hold (`BUCKET_NOT_ON_BACKEND`); a bucket registered
  that way is never public. The feature probe's scratch buckets cannot be
  registered (`BUCKET_RESERVED`).
- `EnsureTenantStorage` refuses a bucket that exists on the backend but is not
  registered: have an operator register it first. Registered buckets are
  unaffected.
- `Bucket.created_on_backend` says whether Paladin created the bucket. A
  delete with `delete_on_backend` is refused for any other
  (`BUCKET_NOT_CREATED_BY_PALADIN`); buckets registered before this release
  count as not created by Paladin.
- A CreateBucket on a name another S3 account owns now fails instead of
  being taken as success.

## v20.1.0 — background jobs pass a trashed tenant by

- Lifecycle expiry, replication, the object-trash hard-deleter, the pending
  upload reconciler and storage-event promotion, storage-layout migrations,
  batch operations and event delivery skip a tenant in the trash, and resume
  on restore. Its queued operations stay `PENDING` and its events stay
  pending meanwhile; a purge removes both with the tenant.

## v20.1.0, sdk/go/v0.45.0 — a delete helper in both SDKs

- `paladin.Delete` (Go) and `paladin.delete` / `adelete` (Python) supply the
  `resource_version` every `DeleteObject` requires: they read the object,
  delete it at that version, read it again if it changed meanwhile (up to
  `DeleteAttempts` / `DELETE_ATTEMPTS`), and treat an object already gone as
  done. A consumer that called `DeleteObject` without a version — refused by
  the server and by both fakes — can switch to them.

## v20.0.0 — a tenant in the trash is frozen

- Every change to a tenant in the trash is refused — `FAILED_PRECONDITION`,
  reason `TENANT_ALREADY_DELETED` — on the data, admin and IAM planes,
  platform admins included: uploads, deletes, copies, tags, collections,
  buckets, quotas, budgets, policies, subscriptions, users, new credentials
  and `UpdateTenant`. (Any other principal was already refused by the tenant
  gate, its own tenant being the trashed one.) Reads, downloads, revocations,
  cancellations and `Get`/`List`/`Restore`/`PurgeTenant` stay open. A tenant
  holding data is removed by restoring, emptying, trashing and purging it.
- A slug a trashed tenant held and a live tenant has since taken names the
  live tenant everywhere; before, which one it resolved to was undefined.

## v20.0.0, sdk/go/v0.44.0 — public collections

- A bucket can be created **public** (`Bucket.public_read`, with
  `provision_on_backend`) and a collection **public**
  (`Collection.access = PUBLIC_READ`): anyone may read its objects, unsigned,
  at `Object.public_url` ([ADR-0027](adr/0027-public-collections.md)). Both
  are fixed at creation, need the new Cedar action `ConfigurePublicRead`
  (built-in for `platform.admin` and `platform.tenant-provisioner`), and a
  public bucket is refused (`BACKEND_FEATURE_UNSUPPORTED`) unless the
  backend's probe found `ANONYMOUS_READ_POLICY` supported — run `TestBackend`
  first.
- In a public collection the server names objects: an upload, multipart
  initiate or copy that supplies a key is refused (`PUBLIC_COLLECTION_RULE`),
  as is a delete without `permanent=true`. `CopyObjectRequest.destination_key`
  is now optional; empty keeps the source's key, as the handler always did.
- A backend's `public_endpoint` is part of every public URL a consumer stored
  while it hosts a public bucket without `public_base_url`; changing it breaks
  them.
- New error reasons: `BACKEND_FEATURE_UNSUPPORTED` (26),
  `PUBLIC_COLLECTION_RULE` (27). Migration 049.
- Both SDK fakes serve public collections (`PublicCollection`,
  `public_collection`).

## v20.0.0, sdk/go/v0.44.0 — a storage backend's S3 features are probed

- `TestBackend` now also probes, on a reachable backend, each S3 feature
  Paladin uses — conditional PUT, SHA-256 checksums, multipart upload,
  server-side copy, form upload, bucket creation, an anonymous-read bucket
  policy — and records what it found (migration 048). `StorageBackend` gains
  `features` and `compatibility`; the console shows both, with a warning for
  each unsupported feature.
- The probe creates and deletes a scratch bucket named `paladin-probe-…`, and
  sets and deletes a policy on it. Credentials that may not do so get those
  features reported `UNKNOWN`; the object checks then run under
  `.paladin-probe/` in the backend's configured bucket.
- `TestBackend` takes longer: up to 20 seconds more on a slow store, inside
  the admin listener's default 30-second write timeout. A deployment that
  lowered `admin.server.write_timeout` below 25 seconds should raise it.

## v20.0.0 — a trashed tenant's credentials stop working

- **Every plane refuses a credential whose tenant is in the trash** —
  `FAILED_PRECONDITION` with reason `TENANT_ALREADY_DELETED` — and one whose
  tenant no longer exists, `UNAUTHENTICATED`. Moving a tenant to the trash
  revokes nothing: restoring it makes its API tokens, capabilities and
  sessions work again. A change reaches every replica at once through the
  `tenant_state` notification (migration 047); a state that cannot be read
  refuses the call as `UNAVAILABLE`.
- Calls with no principal (`Login`, `RefreshToken`), and principals holding
  a platform role (`platform.admin`, `platform.capability-issuer`,
  `platform.tenant-provisioner`), are not affected: their authority is not
  their tenant's, and a trashed platform tenant must not lock out the admins
  who could restore it.

## v19.0.0, sdk/go/v0.44.0 — an internal error no longer carries its cause

- **An RPC that fails on the server's side answers `internal error; request
  id <id>`** with its code (`internal`, `unknown`, `data_loss`), its details
  and its metadata, instead of the error's own text — which carried driver
  messages, table and constraint names. The log line and the trace keep the
  original under the same request id, returned in `X-Request-Id`; a request
  sent without one is given one. Code that parsed an internal error's message
  has nothing to parse.

## v18.0.0, sdk/go/v0.43.0 — capability issuance answers each failure by its kind

- **`CapabilityService/Issue` and `Delegate` no longer answer every failure
  `INVALID_ARGUMENT`.** A malformed request still does. A subject tenant that
  does not exist answers `NOT_FOUND` with the new reason `TENANT_NOT_FOUND`
  — a tenant being provisioned may exist shortly, so a caller can retry on
  that reason — and one in the trash `FAILED_PRECONDITION` with
  `TENANT_ALREADY_DELETED`; before, issuing for a trashed tenant succeeded.
  A store or signer failure answers `INTERNAL`. Code that matched
  `INVALID_ARGUMENT` to mean "tenant not ready" should match the reason.
- `Delegate`'s admin path answers `NOT_FOUND` only for a parent that is not
  there; a store failure reading it is `INTERNAL`.
- The `capability` module's request errors match `ErrInvalidRequest`, and
  their messages now read `capability: invalid request: …`.

## sdk/go/v0.42.0 — a multipart download's checksum is verified

- **A multipart object completed from now on records a composite checksum**:
  the digest of its parts' digests, in S3's COMPOSITE form
  (`<base64>-<parts>`), and `ChecksumDigest.part_size_bytes` beside it. Both
  SDKs recompute it while a whole download streams and fail the read with
  `IntegrityError` on a mismatch, as they already did for an object uploaded
  in one piece.
- A multipart object completed before this release has no checksum recorded
  and is still checked for its size alone; there is nothing to backfill it
  from, since the parts' checksums were never kept.
- An older SDK ignores the new field; a new SDK against an older server sees
  no part size and does not check a composite.

## v17.0.0, sdk/go/v0.41.0 — the SDK fakes refuse what the server refuses

- **`paladintest` (Go) validates every request** with the contract's
  protovalidate rules, as the server does: a test that uploads with no
  content type, or deletes with no `resource_version`, now fails with
  `ErrInvalidArgument` where it used to pass.
- **`DeleteObject` checks `resource_version`**, and every change to an object
  advances it: a stale version is `ErrVersionConflict`. A test that soft
  deletes and then purges must use the version after the soft delete.
- **`ListObjects` refuses `filter`, `order_by` and `sort_order`** as
  `Unimplemented`; it used to list as if they were not set.
- **Python: `paladin.testing.FakePaladin` needs the `testing` extra**
  (`paladin-sdk[testing]`), for protovalidate, and holds requests to the same
  rules — `InvalidArgumentError`, `VersionConflictError`, `UNIMPLEMENTED`.

## v16.0.0, sdk/go/v0.40.0 — the Python SDK's `TLS` needs the `tls` extra

- **`paladin.TLS(...)` raises `ImportError` unless the SDK is installed with
  the `tls` extra**: `paladin-sdk[tls] @ git+…`. `httpcore`, `h2`, `anyio` and
  `cryptography` are no longer installed for everyone; plaintext clients and
  pyqwest's own TLS need none of them.
- **`cryptography` moved to the `tls` and `dpop` extras.** A client given
  `dpop_key=` needs `paladin-sdk[dpop]`, which it was already documented to.

## v15.2.0, sdk/go/v0.39.0 — `CompleteMultipartUpload` returns the stored object

- **`CompleteMultipartUpload` answers with the whole object** — collection,
  key, size, checksum, timestamps — where it carried the name alone. A client
  that read the object back with `GetObject` after completing can stop; the
  SDKs' `CompleteMultipart` / `complete_multipart` still do it against a
  server that answers with the name only.
- New in both SDKs: the control half of a browser-sent multipart upload
  (`BeginMultipart`, `PresignPart`, `CompleteMultipart`, `AbortMultipart`),
  `Ensure`, and a per-key `CapabilityCache`; Python gains `capability_source`.

## v15.1.0, sdk/go/v0.38.0 — SDK idempotency keys, errors and names

- **A context or block idempotency key no longer goes on calls the contract
  declares side-effect free or idempotent**, and the helpers give their
  repeated calls (DownloadObject on a retry, PresignPart per part) keys of
  their own; `UploadMany` / `upload_many` narrow the key to `key/<n>` per
  input. Code that relied on one key reaching every call made with it now
  sees it only on the mutating ones.
- **Python raises `PaladinError` for every failed call**: a code with no kind
  of its own (`UNAVAILABLE`, `INTERNAL`) was a bare `ConnectError`. An
  `isinstance(err, PaladinError)` used to tell the two apart is now always
  true; `InvalidArgumentError` (Go: `ErrInvalidArgument`) is new.
- **Python name constructors check their parts** as `.parse` does:
  `CollectionName("acme", "docs")` raises `InvalidNameError` (the tenant must
  be its id) instead of building a name the server refuses.
- Sessions take client options (`WithSessionClientOptions`; Python
  `transport=`, `tls=`, `**client_options`), serve a cached token while
  another is minted, and the Go SDK reports an IAM outage as `Unavailable`
  rather than `Unauthenticated`.

## v15.0.1, sdk/go/v0.38.0 — a reused `Idempotency-Key` with a different request is refused

- **The same `Idempotency-Key` sent with a different request to the same
  method answers `InvalidArgument`** instead of replaying the first request's
  response. Before, a client reusing one key — the SDKs' context key does,
  inside their download and multipart helpers — got one object's download URL
  under every name. Use one key per request; a retry of the same request
  still replays.

## v15.0.0 — `housekeeping.pending_ttl` and `delete_orphaned_parts` are removed

- **A config that sets `worker.jobs.housekeeping.pending_ttl` or
  `worker.jobs.housekeeping.delete_orphaned_parts` no longer loads.** Neither
  was read. A PENDING object expires with its presigned URL
  (`limits.presign.put_ttl`), and an abandoned multipart upload's parts are
  freed when the multipart reaper aborts it after `multipart_ttl` — whatever
  `delete_orphaned_parts` said. Delete both keys before upgrading.

## v15.0.0 — `storage.backends.<name>.auth.mode` has no default

- **A storage backend that names no `auth.mode` no longer loads.** The schema
  used to fill `default_chain`, so a backend configured without credentials
  quietly used whatever the AWS chain found — environment, the node's role,
  IRSA. Name the mode on every backend; the chart's `primary` already does
  (`static_keys`).

## v14.0.0 — `security.reject_tenant_mismatch` is removed

- **A config that sets `security.reject_tenant_mismatch` no longer loads.**
  The key was read by nothing: the REST middleware it once switched went with
  the move to Connect, and since then a request naming another tenant has
  been refused (or, for a platform admin, acted on and audited) whatever the
  key said. The strict loader rejects it now, so delete it from any values
  file or overlay before upgrading. Nothing about tenant checks changes.

## v11.2.0, sdk/go/v0.31.0 — a multipart upload to a taken key is `AlreadyExists`

- **`InitiateMultipartUpload` at a key another object holds answers
  `AlreadyExists`**, as `UploadObject` always has. It answered `Internal`, so
  a client could not tell a conflict it can act on from a server failure. A
  key is held by an object in any state, the trash included, until a
  permanent delete.
- **`paladintest` and `paladin.testing` hold one object per key as well**, and
  keep an upload's metadata and tags; `LookupObject` finds an object in any
  state but deleted, and `MarkFailed` / `mark_failed` fail a pending one. A
  test that uploaded twice to one key against the fake now meets
  `ErrAlreadyExists` / `AlreadyExistsError`, as it would against the server.

## v11.1.1 — the data plane acts on the tenant a platform admin names

- **A platform admin's data-plane calls on another tenant now reach that
  tenant.** They used to act on the admin's own tenant — empty lists, and
  writes into a same-named collection there. They are now evaluated against
  the target tenant's policies and quotas.
- **Names in one request must agree on the tenant.** A copy or batch whose
  names span two tenants is `PermissionDenied`, and so is a version name or a
  multipart completion naming a tenant other than the caller's, which used to
  be served the caller's own tenant silently.
## v11.0.0 — webhook deliveries no longer carry `X-Paladin-Signature`

- **The body-only `X-Paladin-Signature` is gone**, after one release
  (v10.5.0) beside `X-Paladin-Webhook-Signature`. A subscriber that still
  verifies it refuses every delivery: verify `X-Paladin-Webhook-Signature`
  with `paladin.VerifyWebhook` or `paladin.verify_webhook` instead.

## v10.5.0 — webhook deliveries carry a timestamped signature

- **An HTTP subscription with a signing secret now also receives
  `X-Paladin-Webhook-Signature: t=<unix seconds>,v1=<hex>`**, an HMAC-SHA256 of
  `<t>.<body>` under the same secret. Verify it with `paladin.VerifyWebhook`
  (Go) or `paladin.verify_webhook` (Python), which refuse a delivery more
  than five minutes from the subscriber's clock — a captured delivery can no
  longer be replayed later. Deduplicate on `X-Paladin-Event-Id` against a
  replay inside the window.
- **`X-Paladin-Signature` is deprecated.** It signs the body alone and so
  verifies forever once captured. It is still sent beside the new header for
  this release, and removed in the next: move verification before upgrading
  past it.

## v10.4.1, sdk/go/v0.29.0 — `BatchUpdateTags` is capped like the other batch RPCs

- **The handler refuses more than 10 000 object ids with
  `InvalidArgument`,** as `BatchDelete`, `BatchCopy` and
  `BatchRestoreObjects` already did. The tag handler never had the check,
  and a test had pinned its absence as intentional with no reason given.
- **RPC clients see no change.** `ObjectSelector.names` is already capped at
  100 by the proto validation; the cap reaches only code that calls the
  handler directly.

## v10.0.0, sdk/go/v0.26.0 — money is micros only; the deprecated doubles are gone

The double money fields deprecated beside `*_micros` are removed and their
numbers and names reserved: `CapabilityCaveats.max_budget_amount`,
`CapabilityServiceGetUsageResponse.spent_amount`,
`TenantBudget.max_budget_amount` and `spent_amount`,
`TenantBudgetServiceSetRequest.max_budget_amount`,
`GetTenantSummaryResponse.total_amount` and `max_budget_amount`, and `amount`
on `TopEntry` and `TimeBucket`. Read and send the `*_micros` field instead:
millionths of `unit_code`, so 25 USD is `25000000`.

- **A request that still sends a removed budget is refused** with
  `InvalidArgument`, over the binary protocol — both SDKs' default. Read as
  absent, it would have issued the capability with no budget, or lifted the
  tenant's cap to unlimited.
- **Over Connect JSON the server cannot tell.** Its JSON codec drops unknown
  names, so `"maxBudgetAmount": 25` from a JSON client is ignored and the
  budget is unlimited. Move JSON callers to `maxBudgetMicros` before
  upgrading the server.
- `max_budget_micros` stays `optional`; absent means 0, no budget.


- **`checksum_value` is required** on `UploadObjectRequest` and
  `PresignPartRequest`, and on every `CompletedPart`: base64 of the body's
  digest under the upload's `checksum_algorithm`, as S3 writes it.
  `size_hint_bytes` is now the exact size (0 is an empty object). Both are
  signed into the URL — PUT and part URLs carry `Content-Length`, the
  checksum and, for a PUT, `If-None-Match: *` — and the object store refuses
  any other body. Send every header in `required_headers`. The Go and Python
  SDKs and the console do this for you; a client that presigns itself uses
  `paladin.Checksum` / `paladin.checksum`.
- **A PUT cannot overwrite.** A second PUT through an upload URL answers 412;
  treat it as already stored and complete the object.
- **POST is a real POST policy** binding the size, Content-Type and checksum;
  submit every field in `post_policy.fields`. It cannot refuse an overwrite.
- **Promotion checks the stored bytes** against the registered size and
  checksum; bytes that differ are deleted and the object fails with
  `FailedPrecondition`.
- **`RegenerateUploadUrl` refuses objects registered before this release**
  (no size or checksum to bind): start a new upload instead.
- **Downloads may be bound to the object's ETag** with `require_etag_match`;
  the SDKs always bind theirs. A browser navigation cannot send `If-Match`,
  so the console does not.
- **MCP:** `paladin_upload_object` takes `size_bytes` (was `size_hint_bytes`)
  and a required `checksum_value`; `paladin_presign_part` and each completed
  part need `checksum_value`; `paladin_initiate_multipart_upload` now sends a
  checksum algorithm (it was refused without one).
- **Deploy order:** browser uploads send `x-amz-checksum-*`, `If-None-Match`
  and `If-Match`; the storage endpoint's CORS must allow them and expose
  `ETag` before the console is upgraded.

## v10.5.0 — a Biscuit copy's usage can be read

- **Go: `BiscuitCopy` names the copy's limits** (`Limits`), and names a copy
  carrying limits on a verifier without `MeterCopies` too, where it used to
  refuse it — so such a copy can be read and revoked anywhere.
- **`CopyUsageReader` reads a copy's counters**; implement it beside your
  `Meter` to show them. `CapabilityService.GetBiscuitUsage` and the console's
  "Copy usage" serve them.

## v10.4.0, sdk/go/v0.28.0 — a Biscuit copy can carry request and budget limits of its own

- **Go: a `Meter` of your own should count `Copies`.** `RequestBump`,
  `ChargeRequest` and `ReserveRequest` carry the presented copy's limits;
  check and count each under its revocation id, record the ids on the charge
  and the reservation, and return to them on refund, settle and release.
  `memstore` shows how. Then set `VerifierConfig.MeterCopies`; until you do, a
  copy carrying limits is refused with `ErrCopyCountersNotMetered`.
- **Pass `cap.Copies` on** wherever you build those requests from a verified
  capability.
- **Python: `attenuate` takes `max_requests` and `max_budget_micros`.**
- **`Delegate` from a Biscuit copy narrows from the copy.** A child used to
  be narrowed from the capability's stored record, so it could regain what the
  copy had given up offline. A copy with limits of its own cannot delegate at
  all (`FailedPrecondition`): attenuate it instead.

## v10.1.0 — one copy of a Biscuit can be revoked on its own

- **Go: a verifier with `AcceptBiscuit` needs `BiscuitRevocations`.**
  `NewStandardVerifier` refuses the config without it. Implement
  `BiscuitRevocationStore` beside your `Store` (`memstore.Store` does) and
  pass it wrapped in `NewCachedBiscuitRevocationChecker`, cleared with the
  other cache when a revocation is announced.
- **Revoking a copy reaches only what was attenuated from it.** The copy it
  came from, its siblings and the capability's JWT keep working; revoke the
  capability to stop them all.

## capability/v0.10.0 — the DPoP replay cache is shared across replicas

- **Go: `ReplayCache.Seen` and `DPoPVerifier.Check` take a
  `context.Context` first.** Pass the request's context to `Check`; a
  `ReplayCache` of your own adds the parameter to `Seen` and should honour it.
  `MemoryReplayCache` ignores it.
- **A `ReplayCache` that cannot answer should report the id as seen.** The
  proof is then refused rather than accepted unrecorded.
- **Paladin keeps proof ids in Postgres** (`dpop_seen_jti`, migration 037)
  instead of per process, so a proof replayed against another replica is
  refused. Every request with a key-bound capability costs one write; the
  capability purger deletes expired ids on its existing interval.

## v10.3.0 — batches act only on their own collection, and take restricted capabilities

- **A batch acts only on objects of the collection it names.** An object id
  from another collection of the tenant is reported as not found, like an id
  that does not exist; before, the worker acted on it although the batch was
  authorised for its own collection only.
- **A resource-restricted capability can run `BatchDelete`,
  `BatchUpdateTags`, `BatchRestoreObjects` and `BatchCopy`.** Each object the
  batch acts on must be in scope, or the batch is refused with
  `PermissionDenied` — as is one that would act on none of them, since
  nothing in it is shown to be in scope.
- **`BatchCopy` needs `get` as well as `put`** from a capability — `get` on each
  source, `put` on each destination — and a capability without
  `AllowTaintedRead` cannot copy a tainted object.
- Calls made with a JWT or API token and no capability are unaffected.

## v7.1.0, sdk/go/v0.24.0 — capabilities need the op for operations and storage bootstrap

- **`OperationService` asserts a capability op.** `GetOperation` needs `get`,
  `ListOperations` `list`, and `CancelOperation` `manage`. A capability
  restricted by resource prefix or URI is refused all three, as it already was
  for the batch RPCs that create operations.
- **`EnsureTenantStorage` needs `manage`.** A capability alone authenticates a
  data-plane call and the Cedar permit is tenant equality, so until now any
  capability of the tenant could provision its buckets and collections.
- Calls made with a JWT or API token and no capability are unaffected.


## v7.0.0, sdk/go/v0.24.0 — uploads are held to `limits.*` and bucket constraints

- **`limits.*` is enforced.** `max_object_size` now refuses a larger single
  PUT/POST, `max_multipart_size` a larger multipart upload, and
  `allowed_content_types` any other media type, all with `InvalidArgument`.
  These were documented as enforced and were not; a deployment that relied on
  their being ignored — the chart ships an allowlist — must widen them first.
  A bucket's constraints (`max_object_size_bytes`, part limits,
  `allowed_content_types`, `required_checksum_algorithm`, presign TTL
  ceilings) now apply to uploads, copies and URLs for that bucket, narrowing
  the global limits.
- **Config keys removed.** `limits.presign.default_max_size` (use
  `limits.max_object_size`) and, since #215, `limits.presign.default_ttl` (the
  per-method `put_ttl`/`get_ttl`/`part_ttl` are the defaults). The loader
  rejects unknown keys, so delete them from any override.
- **Part sizes are IEC.** `min_part_size`/`max_part_size` default to `5MiB`/
  `5GiB`; a `min_part_size` below S3's 5 MiB, including the old `5MB`, fails
  at load.
- **Presign TTLs are refused, not shortened.** A TTL above `max_ttl` (or a
  bucket ceiling) is `InvalidArgument` on every presigning RPC, and
  `max_ttl` may not exceed 168h.
- **Bucket creation validates constraints.** Constraints no upload could
  satisfy are refused by CreateBucket.

## sdk/go/v0.23.1 — the Python SDK knows its version under Poetry

- **`sdk_version()`, the `User-Agent` and errors report the release** when
  the package is installed from its git tag by a tool that builds without
  git, as Poetry does through Dulwich. Such a build still records
  `0.0.0+unknown` in its metadata; the SDK now reads the tag the installer
  recorded in `direct_url.json` instead. Nothing to change on the caller's
  side.

## v0.23.0 — TLS that a consumer can wrap, verify and close

- **Go: `TLS.RoundTripper()` returns the rotating transport** `WithTLS` and
  `WithTransferTLS` use, as a `*RotatingTransport`, for a client of your own
  that wraps it — give it to `WithHTTPClient` or `WithTransferHTTPClient`.
  After a rotation every new request, HTTP/2 included, goes on a connection
  with the new files; before, a busy HTTP/2 connection kept taking requests
  on the old certificate. `TLS.Transport()` is unchanged.
- **Python: `TLS(server_id=…, verify_peer=…, min_version=…)`**, as in Go,
  with the same errors by name (`ServerIDError` and the rest, each a
  `ValueError`). The connections under `TLS` now run on the standard
  library's `ssl` under httpcore, which the SDK depends on: pyqwest cannot
  check a peer. After a rotation no request goes on an old connection, and the
  old ones close once idle. A pyqwest-only setting passed to
  `TLS.sync_transport()` still works, with a `DeprecationWarning`, for one
  release.
- **Python: the exit abort reported against 0.17 did not reproduce.** 200
  runs each on macOS — 0.17.0, 0.17.0 with grpcio, and this release over
  mutual TLS — exited cleanly, so nothing changed for it. A stress test now
  makes and drops clients and transfers in fresh interpreters, 200 times per
  CI run, and fails on any abort.

## v6.7.0, sdk/go/v0.20.0 — the SDKs answer a consumer's review

The contract does not change. What a caller may notice:

- **Python: a generated client takes `http_client=client.http_client()`.**
  The SDK reads the server's release and `Retry-After` at the transport now,
  not from connect-python's internals. `connect()` builds such a client
  itself; one built without it raises errors with no `server_version` and
  warns once. An `http_client` of your own wraps its transport in
  `paladin.RelaySyncTransport`.
- **Go: an RPC through `WithTLS` has no response-header timeout**, as without
  TLS; its context bounds it. Transfers keep theirs.
- **Go: `TLS.MinVersion`** raises the floor from TLS 1.2. After a rotation,
  connections on the old files close once idle.
- **The fakes complete without an ETag**, return a completed object on a
  repeat, and serve `EnsureTenantStorage`, as the server does.
- **A Python build without git** reads its version from a tag's source
  archive, or reports `0.0.0+unknown` instead of `0.0.0`.


## v0.14.0 — the Python SDK's transfers are declared once, stream and verify

The contract does not change. The Python SDK's `upload` and `download` now
match the Go SDK's, and break code written against 0.13:

- **Presigned requests go through a `Transfer`.** Pass one to
  `connect(…, transfer=paladin.Transfer(…))`; without it a shared default is
  used. They no longer go through `urllib`, so a proxy or TLS setting made for
  `urllib` no longer reaches them: give the `Transfer` a `transport`.
- **Redirects are refused.** A redirect from storage is now a
  `TransferError` with its 3xx status.
- **`TransferError(method, host, status, body)`** gains `host`, the host the
  request went to.
- **A whole download is verified**: `IntegrityError` when the size or the
  recorded checksum does not match. `download_stream` streams the content
  instead of returning it whole; `download` still returns bytes.
- **A single-PUT upload records its SHA-256** on the object.

## v0.13.0 — the Go SDK's transfers are declared once, stream and verify

The contract does not change. The Go SDK's `Upload` and `Download` do, and
break code written against 0.12:

- **The HTTP client for presigned requests moves to the client.**
  `UploadOptions.HTTPClient` and `Download`'s `httpClient` argument are gone.
  Declare it once with `paladin.WithTransfer(paladin.NewTransfer(
  paladin.WithTransferHTTPClient(c)))`; every `Upload` and `Download` through
  that client uses it.
- **`Download` returns an `*ObjectReader`.** `Download(ctx, data, name, nil)`
  becomes `Download(ctx, data, name, paladin.DownloadOptions{})`; the reader is
  the `io.ReadCloser` it returned, and `r.Object` the object.
- **A whole download is verified.** Its last `Read` returns an
  `*IntegrityError` rather than `io.EOF` when the size or the recorded
  checksum does not match. Code that treated any error at the end of the
  content as the end of the content now sees it.
- **Redirects are refused.** The default transport used to be
  `http.DefaultClient`, which follows them; a presigned URL never redirects
  legitimately, and following one sends its signed headers elsewhere. A
  redirect is now a `*TransferError` with its 3xx status.
- **A single-PUT upload records its SHA-256** on the object, through
  `CompleteObject`'s `checksum_value`.

## v0.12.0 — the SDKs sign in, connect every plane, and stamp idempotency keys

The contract gains one RPC, `EventSubscriptionService.RedriveFailedDeliveries`;
nothing in it changes. The SDKs change, and three of the changes break code
written against 0.11 (ADR-0018):

- **Every call with side effects carries an `Idempotency-Key`.** A unary call
  whose `idempotency_level` is unknown gets the context's key, else its
  request's `idempotency_key` field, else a fresh one, kept across retries.
  Each call without a key of its own gets a fresh one, so two calls are still
  two operations; only a key held across several calls — one context from
  `WithIdempotencyKey`, one `idempotency_key` block around a loop — answers
  every call after the first with the first response. Set a fresh key per
  logical operation. A call that must go out with no key at all takes
  `WithoutIdempotencyKey` / `no_idempotency_key`.
- **Such calls are now retried** on `Unavailable` and `ResourceExhausted`
  under `WithRetries`/`Retry`, since they carry a key; before, only calls
  made with an explicit key were.
- **A retry that cannot start before the deadline is not made**, and the
  server's error is returned rather than the context's. Code that matched
  `context.DeadlineExceeded` after a retried call now sees the server's code.

Added: `Session`/`AsyncSession` and `StaticToken`, `Connect`/`connect` with a
client for every service of each plane, `Pages`, `Wait`, `Mask`, `Upload`,
`Download`; `WithAPIToken`/`api_token`, `WithHeader`/`headers`, and a
`User-Agent` naming the SDK. The Python `Client` takes `token_source` and
`audience`. Retries wait a random share of the doubling ceiling and never less
than the server's `Retry-After`.

## v4.0.0, sdk/go/v0.11.0 — clients read the contract; the three prefix lists are gone

No proto change and no wire change. `backend/internal/rpcmeta` answers "is this
a read" and "should a client stamp an Idempotency-Key" from the descriptor, and
the console, the seeder, the MCP bridge and the server interceptor all ask it.

**What a client should send, stated once.** Stamp a key iff the method declares
`IDEMPOTENCY_UNKNOWN`. `NO_SIDE_EFFECTS` changes nothing, so a key buys a row
in `idempotency_keys` and a chance of serving a stale snapshot. `IDEMPOTENT` is
already safe to repeat, so a key buys a row and no safety. What is left is
every call whose repeat nobody has promised anything about.

**Two behaviours change**, and both are the descriptor being right where the
prefixes were not:

- `RestoreObjectVersion` no longer gets a key. The `Restore` prefix swept it
  in; it takes `resource_version`, so a repeat writes the same value or fails
  `Aborted`.
- Credential minting — `Login`, `RefreshToken`, `ExchangeAudience`,
  `SwitchTenant` — now does. Clients used to withhold it because replaying a
  rotated refresh token is wrong. That is true, and it is enforced on the
  server, which refuses to memoize those four at all
  (`middleware.CredentialMintingProcedures`). An Idempotency-Key is a caller's
  de-duplication token, not a request to cache. Methods that mint a credential
  and are memoized (`CapabilityService/Issue`, `APITokenService/Create`,
  `UserService/ResetPassword`) store their response with the credential cleared
  and answer a repeated key with `AlreadyExists`.

If you integrate with Paladin, this is the rule to implement. `buf` puts
`idempotency_level` in every generated descriptor;
`@bufbuild/protobuf` exposes it as `method.idempotency`, and the Go runtime as
`MethodOptions.GetIdempotencyLevel()`.

## v4.0.0, sdk/go/v0.11.0 — 112 of 142 RPCs declare an idempotency_level

Nine more: one read and eight idempotent writes. The remaining 30 are the
honest residue — every one of them creates, mints, charges or submits, and
`IDEMPOTENCY_UNKNOWN` is the right answer for all of them.

**`GetDispatcherStats` was never a write.** It was reported as one because the
verb list matched prefixes, and `Dispatch` swallowed `DispatcherStats` — an
outbound HTTP GET for the dispatcher's stats page. The verb now has to end at a
word boundary. A genuine read stayed undeclared for months for looking guilty.

**Two are OCC-guarded**: `RestoreObjectVersion` and `RenameTenantSlug` carry
`resource_version`, so a repeat writes the same value or fails `Aborted`.

**Six carry a written reason**, each read out of the SQL rather than inferred
from the verb — which is what made `RotateCredentials` look safe:
`SetObjectLegalHold` and `SetObjectRetention` are `ON CONFLICT DO UPDATE` to
the value supplied; `GrantScopes` merges through a dedup keyed on the scope
string, so it is a set union; `ResetPassword` sets the password to the one
given (the bcrypt hash differs per call because the salt does, but which
password works does not); `UpdateMine` upserts one settings row; and
`TestBackend` re-probes and overwrites the health row — the same RPC whose
proto comment says "Read-only" while it writes, which is why it is idempotent
and not a read.

**`RestoreTenant` and `ChangePassword` are deliberately left undeclared.** Both
converge on state, and both answer a repeat with an error: the restore query is
`WHERE deleted_at IS NOT NULL`, so a second call touches no row and returns
`ErrNotTrashed`, and `ChangePassword` checks the old password, which the first
call already invalidated. A proxy retrying either would report a failure for an
operation that succeeded. The OCC pair above answer `Aborted`, which is the
standard "re-read and retry" signal; these two do not.

**Cutting the baseline.** This needs `api/v0.9.0`.

## v4.0.0, sdk/go/v0.11.0 — 103 of 142 RPCs declare an idempotency_level

Thirteen more `NO_SIDE_EFFECTS`, and they are the ones the earlier passes said
were unreachable: `GetHealth`, `GetQuota`, `GetObjectTags`, `GetObjectLock`,
`GetObjectVersion`, `ListObjectVersions`, `GetSubscription`,
`ListSubscriptions`, `GetTenantDefaultBinding`, `GetConfig`,
`GetPlatformStats`, `Summarize`, and `HealthService.GetVersion`.

**Why they were invisible, in three layers.** The guard globbed `handler*.go`,
a prefix match that never opened `lock_handler.go` or `version_handler.go`. It
accepted only `*Handler` receivers, while the Connect layer's are `*…Server`.
And it indexed per package, encoding an assumption the tree does not honour:
`QuotaService.GetQuota` is a method on `*QuotaServer` that dispatches into
`H.GetTenantQuota` — a different name, in a different package. Each of the
three hid the others. Handler bodies actually checked went from 52 to 108.

**The write detector was answering wrongly too.** A probe over what was still
undeclared reported `RenameTenantSlug`, `Delegate`, `Issue` and
`MigrateTenantStorageLayout` as writing nothing. They call `Rename`,
`Delegate`, `Mint` and `Migrate` — words the verb list did not have. Three
rounds of adding words is the honest measure of a name-based detector: it finds
what someone thought to name, which is why every annotation is still read by
hand and this only keeps it true afterwards.

**`DownloadObject` is deliberately NOT annotated.** With the deeper walk it
reports `RecordPresign` and `ChargeRequest`: it records the presign it issues
and charges the tenant's quota. It reads like a read and is not one.

**39 remain undeclared, and none of them look like a read** — the census test
prints the list on every run, so the remaining gap is visible rather than
inferred.

**Cutting the baseline.** This needs `api/v0.8.0`.

## v4.0.0, sdk/go/v0.11.0 — 90 of 142 RPCs declare an idempotency_level

Extends the previous entry; the same procedure and the same reasoning. 54 more
declarations: 44 `IDEMPOTENT` and 10 `NO_SIDE_EFFECTS` on method names that
exist on two services each.

**What an intermediary may now do.** `IDEMPOTENT` invites a retry on failure.
Every RPC carrying it is one of three shapes, and a test enforces that: it
takes `resource_version` (a repeat either writes the same value or loses the
OCC check and fails Aborted), it removes something (removing what is gone is a
no-op), or it appears in `idempotentByArgument` with a written reason. An
earlier draft declared `RotateCredentials` idempotent — two rotations mint two
credential pairs — and that guard now fails on exactly that.

**Still unannotated: 52.** Most genuinely need an Idempotency-Key and
`IDEMPOTENCY_UNKNOWN` is the honest value. Fourteen do not: they are reads
whose handlers hang off receivers the guard's index did not reach
(`*VersionHandler` and similar). They stay unannotated until each is found and
checked, because an annotation nothing verifies is the failure this work is
about. `RestoreObjectVersion` is also held back deliberately — it makes a named
version current and demotes the previous one, and what a repeat does was not
clear enough from the code to promise anything.

**Cutting the baseline.** This needs `api/v0.7.0`.

## v4.0.0, sdk/go/v0.11.0 — 36 read RPCs declare `idempotency_level = NO_SIDE_EFFECTS`

A deliberate breaking change under the procedure above: `buf` puts
`RPC_SAME_IDEMPOTENCY_LEVEL` in the WIRE category, so declaring the option at
all trips the gate. Nothing about the request or response bytes changes.

**What it means for a client.** `NO_SIDE_EFFECTS` tells gRPC intermediaries the
call is safe to retry on their own. For these 36 it is: each was checked
against its handler, not against its name. If you run a proxy that acts on the
option, expect it to start retrying these reads — which is the point.

**Why only 36 of 142.** The remainder are unannotated, and
`IDEMPOTENCY_UNKNOWN` — the default — is the honest value for them: it promises
nothing. Annotating the rest needs the same per-handler check, and a wrong
annotation is a wrong wire contract that costs another baseline to fix. Three
draft classifications built from method-name prefixes each got RPCs wrong
(`RotateCredentials` is not idempotent; `BatchDeleteObjects` is), and the proto
comment on `TestBackend` says "Read-only" while the handler persists the probe
result via `SetHealth`. Names and comments were not a usable source; handlers
were.

**What keeps it true.** `internal/api/idempotency_contract_test.go` parses
every handler behind a NO_SIDE_EFFECTS RPC on each build and fails if it
reaches a write, directly or one hop through a helper. Verified by mutation in
both shapes.

**Cutting the baseline.** This needs `api/v0.6.0`; see the procedure above.
Until it is tagged and `breaking_against` bumped, `verify-all` fails on
this change by design.

## v4.0.0, sdk/go/v0.11.0 — API tokens are addressed by resource name

`APITokenService` was the only service in the API where `name` did not mean a
resource name, and the only one whose RPCs took a bare uuid.

| Message | Was | Now |
| --- | --- | --- |
| `APIToken.name` | the operator's label, e.g. `ci-uploader` | the resource name, `tenants/{tenant}/apiTokens/{id}` |
| `APIToken.display_name` | — | the label (field 3, formerly `name`) |
| `Create.tenant_id` | bare uuid | `parent`, `tenants/{tenant}` |
| `Create.name` | the label | `display_name` |
| `List.tenant_id` | bare uuid | `parent`, `tenants/{tenant}` |
| `Revoke.id` | bare uuid | `name`, `tenants/{tenant}/apiTokens/{id}` |
| `GetUsage.id` | bare uuid | `name`, same shape |
| `GetUsageResponse.id` | bare uuid | `name`, echoes the request |

**Why it had to change rather than being tidied later.** `api_tokens` carries
FORCE row-level security keyed on the session tenant. An RPC holding only an id
cannot scope its query, and cannot discover the tenant either — the row that
would tell it is the one RLS is hiding. So `Revoke` and `GetUsage` were
unreachable across tenants by construction: a platform admin could see another
tenant's tokens and not revoke one, which is the operation the visibility is
for. Carrying the parent in the address breaks that circle without adding a
privileged read path around the enforcement mechanism.

**What callers have to change**

- `Create({tenant_id, name})` → `Create({parent: "tenants/<t>", display_name})`.
- `List({tenant_id})` → `List({parent: "tenants/<t>"})`.
- `Revoke({id})` → `Revoke({name: "tenants/<t>/apiTokens/<id>"})`.
- `GetUsage({id})` → same `name` shape; the response field is `name` too.
- Anything reading `APIToken.name` as a label reads `display_name` now. Note
  this is the dangerous one for a JSON client: the field still exists and still
  carries a string, so nothing fails — it just renders a resource name where a
  label used to be.

`APIToken.id` and `tenant_id` are unchanged and still returned, so a caller
that wants the raw parts does not have to parse the name.

## v4.0.0 — a failed operation fills `Operation.error`, not `Operation.response`

`Operation.result` is a oneof of `google.rpc.Status error` and
`google.protobuf.Any response`. Both API planes used to put every stored
payload — failures included — into `response`, and never set `error` at all.
The stored `error_code` and `error_message` reached no client, and a caller
that asked `result.case == "error"` to tell a failure from a success got
"success" for every failed operation. The console's ops drawer and dashboard
widget both asked exactly that.

Now an operation in FAILED or CANCELLED fills `error`:

- `code` — the canonical code: `CANCELLED` for a cancellation, `ABORTED` for
  `WORKER_LOST` (the work may be half-applied), `UNIMPLEMENTED` for an
  unknown operation type, `UNKNOWN` otherwise.
- `message` — the stored `error_message`, falling back to the code when the
  row has no message.
- `details[0]` — the payload that used to be in `response`, unchanged, as an
  `Any`-wrapped `Struct`. A reclaimed operation's payload also carries
  `last_progress: {processed, total}`: the last snapshot the worker wrote
  before it died, which is a lower bound — progress writes are throttled to
  about one a second.

A client that read failure detail out of `response` needs to read
`error.details[0]` instead. A client that only reads successes is unaffected:
the `response` arm still carries them.

## v4.0.0, sdk/go/v0.11.0 — `force` is gone from the delete RPCs

One word meant four different things, and two of them were dangerous.

| RPC | `force` used to mean | Now |
| --- | --- | --- |
| `DeleteTenant` | skip the trash and hard-delete | **removed** — `DeleteTenant` trashes, `PurgeTenant` destroys |
| `DeleteBackend` | "delete even if buckets reference it" | **removed** — it never could; `buckets.backend_id` is `ON DELETE RESTRICT` |
| `DeleteBucket` | waive the OCC guard | renamed `skip_version_check` |
| `DeleteCollection` | documented as "ignore objects", implemented as "waive OCC" | renamed `skip_version_check`, doc corrected |

An integrator who learned the word on tenants and applied it to buckets was
turning off the concurrency check while believing they were insisting harder.
That is the kind of mistake an API should make impossible to make.

`skip_version_check` now means exactly one thing everywhere it appears: waive
the optimistic-concurrency guard. Nothing else in the API is spelled `force`.

**What callers have to change**

- `DeleteTenant(force=true)` → `DeleteTenant(...)` then `PurgeTenant(...)`.
  Two calls, and the destructive one names itself.
- `DeleteBackend(force=true)` → delete the buckets first. The flag never
  worked; it only turned a clear conflict into a raw SQLSTATE under
  `Internal`.
- `DeleteBucket(force=…)` / `DeleteCollection(force=…)` → rename the field to
  `skip_version_check`. Same meaning, same behaviour.
- `resource_version` is now required by the schema on `DeleteTenant` and
  `DeleteBackend`, not by a handler branch — with no bypass flag left, there
  is nothing for an omission to be legitimate for.

Field numbers 3 on `DeleteTenantRequest` and `DeleteBackendRequest` are
reserved, so nothing can silently reuse them.
