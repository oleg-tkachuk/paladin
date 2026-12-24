# Architecture Decision Records

Each ADR captures one significant, hard-to-reverse decision: the context,
the choice, and its consequences. Numbered sequentially; never delete or
renumber a landed ADR — supersede it with a new one and link back.

Status vocabulary: **Accepted** (decided + implemented), **Proposed**
(decided in principle, implementation pending — carries the plan),
**Superseded by NNNN**, **Deprecated**.

| ADR | Title | Status |
|-----|-------|--------|
| [0001](0001-otel-observability-baseline.md) | OpenTelemetry observability baseline | Accepted |
| [0002](0002-api-error-connect-mapping.md) | Centralized error → Connect-code mapping | Accepted |
| [0003](0003-transactional-outbox.md) | Transactional event outbox | Accepted |
| [0004](0004-table-backed-audit-outbox.md) | Crash-durable (table-backed) audit outbox | Accepted |
| [0005](0005-cnpg-ha-ownership.md) | CNPG Postgres HA ownership & verify-full TLS | Accepted |
| [0006](0006-deferred-roadmap.md) | Deferred roadmap (single-binary planes, event sinks, …) | Superseded by BACKLOG.md, 0009, 0015; superseded in part by 0047 |
| [0007](0007-postgres-connection-headroom.md) | Postgres connection headroom & pooling ownership | Accepted |
| [0008](0008-mcp-oauth-resource-server.md) | MCP server as an OAuth 2.1 Resource Server | Accepted |
| [0009](0009-oauth-authorization-server.md) | OAuth 2.1 Authorization Server (IAM-as-AS) | Accepted |
| [0010](0010-capability-as-establishing-credential.md) | A capability may establish identity on the data plane | Accepted |
| [0011](0011-narrow-role-for-tenant-provisioning.md) | A narrow role for tenant provisioning | Accepted |
| [0012](0012-machine-principals-may-delete-their-own-objects.md) | Cedar knows the credential kind; machines may delete their own objects | Accepted |
| [0013](0013-object-lock-retention-and-legal-hold.md) | Object Lock — retention a mode of Paladin cannot lift | Accepted |
| [0014](0014-canonical-resource-names.md) | Canonical resource names (A + B + C) | Accepted |
| [0015](0015-per-tenant-bucket-layout.md) | Per-tenant bucket layout | Accepted; superseded in part by 0051 |
| [0016](0016-cedar-tenant-membership-isolation.md) | Cedar tenant-membership isolation | Accepted |
| [0017](0017-single-identity-model-and-naming.md) | One identity model, one naming convention | Accepted |
| [0018](0018-sdk-layers.md) | The SDKs as three layers over the generated clients | Accepted |
| [0019](0019-object-search-and-read-replica.md) | Object search under RLS, and an opt-in read replica | Accepted |
| [0020](0020-sdk-integration-grade.md) | The SDKs to integration grade | Accepted |
| [0021](0021-biscuit-copies.md) | Biscuit copies — narrowed offline, revoked and counted by block | Accepted |
| [0022](0022-data-plane-acts-on-the-named-tenant.md) | The data plane acts on the tenant a platform admin names | Accepted |
| [0023](0023-one-metrics-contract.md) | One metrics contract from process to alert | Accepted |
| [0024](0024-credential-actions-and-the-capability-issuer-grant.md) | Credential actions named per resource; the capability issuer's built-in grant | Accepted |
| [0025](0025-bucket-quotas-are-platform-configuration.md) | Bucket quotas are platform configuration, outside RLS | Accepted |
| [0026](0026-storage-backend-features-are-probed.md) | A storage backend's S3 features are probed, recorded and shown | Accepted |
| [0027](0027-public-collections.md) | Public collections — anonymous reads from a public bucket | Accepted |
| [0028](0028-bucket-ownership.md) | A bucket row is a claim — Paladin registers only what it means to manage | Accepted |
| [0029](0029-capability-outside-the-request-path.md) | Capabilities for work the verifier does not see | Accepted |
| [0030](0030-agpl-with-apache-client-surface.md) | AGPL for the service, Apache-2.0 for what clients embed | Accepted |
| [0031](0031-capability-verify-then-handler.md) | A capability is verified in the interceptor and checked in the handler | Accepted |
| [0032](0032-every-bucket-has-a-tenant-owner.md) | Every bucket has a tenant owner, and sharing is granted | Accepted |
| [0033](0033-console-separates-platform-from-tenant-workspace.md) | The console separates the platform from a tenant's workspace | Accepted |
| [0034](0034-the-product-releases-as-a-train.md) | The product releases as a train; the dev cluster follows dev builds | Accepted |
| [0035](0035-an-oauth-grant-is-bound-and-its-scopes-enforced.md) | An OAuth grant is bound to its client, and its scopes are enforced | Accepted |
| [0036](0036-the-mcp-server-is-its-own-audience.md) | The MCP server is its own audience and exchanges the caller's token | Superseded in part by 0041 |
| [0037](0037-revocation-answers-cached-by-the-signal.md) | Revocation answers are cached for as long as the revocation signal vouches for them | Accepted |
| [0038](0038-a-capability-does-what-its-caveats-allow.md) | A capability does what its caveats allow, without a tenant policy | Accepted |
| [0039](0039-the-name-is-qualified-where-it-is-published.md) | Paladin keeps its name, qualified wherever it is published | Accepted |
| [0040](0040-policy-history-kept-by-triggers.md) | A policy's history is kept by triggers, with the writer the pool names | Accepted |
| [0041](0041-the-mcp-server-exchanges-for-a-capability.md) | The MCP server exchanges the caller's token for a capability that acts for the user | Accepted; superseded in part by 0047 |
| [0042](0042-limes-errors-answered-by-code.md) | An error about a presented capability is answered by its limes code | Accepted |
| [0043](0043-sdk-delivery-stabilization.md) | Stabilize how the SDKs are delivered | Accepted |
| [0044](0044-event-fan-out-in-the-dispatcher.md) | An event is fanned out by the dispatcher, not in the producer's transaction | Accepted |
| [0045](0045-the-product-restarts-at-0x.md) | The product restarts at 0.x, and a major is cut by hand | Accepted |
| [0046](0046-rate-limits-off-the-request-path.md) | Request rate limits count in Valkey when one is configured, and in memory synced to Postgres otherwise | Accepted |
| [0047](0047-sessions-signed-by-iam-alone.md) | Session tokens are signed with a key only the IAM role holds | Accepted |
| [0048](0048-the-console-holds-no-token.md) | The console renders the UI, and a Go session role holds the session | Accepted |
| [0049](0049-the-console-ships-as-a-static-export.md) | The console ships as a static export behind a small Go server | Accepted |
| [0050](0050-bucket-replication-copies-between-any-backends.md) | Bucket replication copies between any two backends, keeping state per object | Accepted |
| [0051](0051-an-object-records-the-bucket-its-bytes-are-in.md) | An object records the bucket its bytes are in, and a storage migration moves objects one by one | Accepted |
| [0052](0052-an-object-row-owns-its-storage-key.md) | An object row owns its storage key | Accepted |
| [0053](0053-a-share-link-is-a-capability-behind-a-secret-url.md) | A share link is a capability behind a secret URL | Accepted |
| [0054](0054-every-object-version-owns-its-bytes.md) | Every object version owns its bytes, under a key of its own | Accepted |
| [0055](0055-policy-replay-reads-recorded-decisions.md) | Policy replay reads recorded decisions, not the audit log | Proposed |

The deferred-work register that feeds these decisions is
[`../../BACKLOG.md`](../../BACKLOG.md); an item graduates from BACKLOG to
an ADR once a direction is chosen.
