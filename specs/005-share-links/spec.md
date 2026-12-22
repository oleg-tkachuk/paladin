# Feature Specification: Share Links

**Feature Branch**: `005-share-links`

**Created**: 2026-12-16

**Status**: Implemented behind `features.share_links`; deferred parts are in [BACKLOG.md](../../BACKLOG.md#share-links-what-the-first-cut-leaves-out)

**Decision record**: [ADR-0053](../../docs/adr/0053-a-share-link-is-a-capability-behind-a-secret-url.md)

**Input**: "Share links: revocable, with a TTL and a download limit, built on limes."

A share link is a URL for one object that anyone holding it can download. The
owner can revoke it, it expires, and it stops after a set number of downloads.
Each link is backed by a limes capability, so revocation, TTL and the request
ceiling reuse machinery Paladin already has.

## Problem and goals

`PresignDownload` is the only way to hand an object to someone without a
Paladin credential today. Its URL is signed by the store, so Paladin cannot
revoke it, count its uses, or audit who opened it. Its TTL is also capped by
`limits.presign.max_ttl`, which SigV4 limits to 7 days.

Goals:

- An owner creates a link for one object with an expiry and an optional
  download limit.
- The owner revokes a link, and redemption stops within the revocation
  propagation window (ADR-0037).
- Every redemption is counted, audited and metered like any other download.
- Bytes still never pass through Paladin: redemption ends in a short-lived
  presigned GET.
- Tenant Cedar policy can forbid sharing, for example per collection.

## Non-goals

- Upload links ("drop a file here"). They need a different caveat set and
  abuse controls.
- Links to a prefix or a whole collection. Public collections (ADR-0027)
  already cover published content.
- Password-protected links. Possible later as an extra check at redemption.
- Email delivery of links. Paladin is engineer-operated and sends no mail
  (same call as `ResetPassword`).
- A CDN-cacheable URL. Every redemption calls Paladin by design.

## User stories

1. An operator opens an object in the console, picks Share, sets 3 days and
   5 downloads, and copies the link into a support ticket.
2. An application calls the SDK to create a link for a generated report and
   emails it to its own customer.
3. The operator sees a link was forwarded too widely, opens the collection's
   Shares list, and revokes it. The next click gets 410 Gone.
4. A security reviewer lists every active link in a tenant with its creator,
   expiry and downloads used.
5. A tenant admin writes a Cedar `forbid` on `CreateShareLink` for
   collections tagged `confidential`.

## Design

A share link is a row that points at a limes capability. The capability
carries the limits; the row carries what limes does not know: the secret in
the URL, the object it was made for, and who made it.

```mermaid
flowchart LR
    open["Recipient opens link"] --> check["Check id and secret"]
    check -- "no match" --> nf["404 Not found"]
    check --> live{"Link live?"}
    live -- "revoked, expired, used up" --> gone["410 Gone"]
    live -- "yes; POST if limited" --> charge["Charge one download"]
    charge --> redirect["302 to presigned GET"]
    redirect -- "URL lives 60 s" --> bytes["Bytes come from S3"]
```

A wrong secret and an unknown id look the same to the caller; everything
after the redirect goes straight to the store.

### The capability behind a link

| Caveat | Value |
| --- | --- |
| `ops` | `get` only |
| `resource_uris` | the one object's canonical name (ADR-0014) |
| `request_ceiling` | `max_requests` = the download limit, or `unlimited_requests` |
| expiry | the link's `expires_at`, at most `limits.share.max_ttl` (default 7 days, configurable to 90) |
| `source_ip_cidr` | optional, from the request |
| `allow_tainted_read` | false, always: a tainted object stops serving its links |

The capability is issued by the server and never returned to the caller.
Its parent is the tenant's **share root**, not the caller's credential:

- **Share root.** One capability per tenant, created on the first link, held
  only by the server and used only to issue link capabilities. `Delegate`
  cuts a child's expiry to its parent's, so the root is issued for
  `limits.share.root_ttl` (default 1 year, at least twice the configured
  `max_ttl`) and a new root replaces it once less than `max_ttl` of its life
  is left. Earlier roots stay until their last link ends; revoking a root
  ends every link under it, the tenant-wide kill switch. A charge
  debits the capability and each ancestor, so a link delegated from its
  creator would spend the creator's request budget on every download and
  could not outlive the creator's capability (15 min by default).
- **Narrowing is checked at create time.** The caller must be allowed `get`
  on the object and, when it is a capability, hold `share` in its `ops`; the
  link's TTL and IP range must fit inside the caller's own. A request wider
  than the caller is refused with `PERMISSION_DENIED`.
- **Cascade is explicit.** The row records `parent_capability_id`, the
  caller's capability when it is one. A revocation of that capability, or of
  any of its ancestors, revokes the links made under it: the revocation
  listener (ADR-0037) looks the ids up by that column and calls
  `RevokeShareLink` with reason `parent_revoked`. A parent that merely
  expires does not end its links.

### Data model

A new table `share_links`: `id` (UUIDv7), `tenant_id`, `object_id`,
`version_id`, `capability_id`, `parent_capability_id` (nullable, indexed),
`secret_hash`, `created_by`, `created_at`, `expires_at`,
`content_disposition`, `note`, `revoked_at`, `revoke_reason`. Downloads used
are read from the capability's request counter, not stored twice.

A link pins Paladin's own object version (`objects.current_version_id` at
create time), not the store's ETag: a store ETag can change when an object
moves between stores (multipart and store-specific schemes differ), which
would orphan every link to it.

A second table `share_link_sessions` holds download sessions (see
Redemption): `id`, `share_link_id`, `token_hash`, `created_at`,
`expires_at`.

### The URL

`https://<share host>/s/<id>.<secret>`, where the secret is 32 random bytes
in base64url. The share host (`share.public_url`) is its own origin, separate
from the API and the console, and never receives or sets a credential
cookie: it serves HTML (the interstitial below), and an HTML response on the
API origin would put every session on that origin in reach of a flaw in it.
It also lets a tenant put links behind its own domain later. Only its SHA-256 is stored, so a database read does not yield
working links. The URL never carries the capability token itself: a Biscuit
is too long for a URL and would leak its caveats.

### Redemption

The `api` role serves `GET`, `HEAD` and `POST /s/{id}.{secret}` on the share
host, outside Connect RPC:

1. Parse the path strictly (fixed lengths, base64url alphabet) before any
   database read. Look up the row by `id` and compare the secret hash in
   constant time, hashing even when no row is found. Unknown or wrong gives
   404, the same answer for both.
2. Revoked, expired or exhausted gives 410 Gone. The pinned version deleted
   or tainted also gives 410.
3. Find or start a download session (below). A new session charges one
   request against the capability atomically; a charge refused at the
   ceiling is 410. A presign or audit failure after the charge refunds it
   (`RefundLastCharge`).
4. Answer 302 to a presigned GET of the pinned version with a TTL of
   `limits.share.redirect_ttl` (default 60 s), `Content-Disposition` from the
   row, and `Cache-Control: no-store`.

`HEAD` answers from the row and the object (size, type, state) and charges
nothing.

**Download sessions.** One download is one session, not one redirect. A
redemption that charges sets a cookie, scoped to the share host and the
link's path (`HttpOnly`, `Secure`, `SameSite=Strict`), holding a random
session token stored hashed in `share_link_sessions`. A redemption that
presents a live session token is redirected again without a charge, so a
browser or download manager that resumes with `Range` after its presigned URL
expired, or that splits a file into parallel ranges, comes back for a fresh
URL and spends nothing. The session lives `limits.share.session_window`
(default 30 min) and is checked against the row on every use, so revoking the
link ends its sessions too. A client that keeps no cookies, such as `curl`
without a jar, gets one download per redemption.

`limits.share.redirect_ttl` stays short because the session, not the URL,
carries resume; it is still raised to cover one request for large objects
(`redirect_ttl + size / limits.share.min_throughput`, default 1 MB/s, at most 1 h), so a
single unbroken transfer of a big file does not need a second redirect.

When the link has a download limit, a GET first returns a small HTML page
with a Download button that POSTs to the same path. Only the POST charges.
This keeps chat and mail link previewers from spending downloads. A link with
no limit redirects on GET. The `Accept` header does not skip the page: a
previewer can send any header, so API clients POST (`curl -X POST -L`).

The page is a static template: no field of the row, the `note` included, is
rendered into it beyond the file name and size, escaped. It is served with
`Content-Security-Policy: default-src 'none'; style-src 'self'; form-action
'self'; frame-ancestors 'none'`, `X-Content-Type-Options: nosniff` and
`Referrer-Policy: no-referrer`.

### Revocation

`RevokeShareLink` sets `revoked_at` and revokes the capability. Redemption
checks both, so a revoke is visible at once on the row and within the
ADR-0037 window everywhere else, and it ends the link's download sessions on
their next use. A presigned URL already handed out keeps working until its
redirect TTL ends: that is the stated limit of revocation. Trashing the
tenant, deleting the pinned version or revoking the capability the link was
made under (explicit cascade, see above) also ends the link. Deleting the
user who made it does not: the tenant owns the link.

## API

A new `ShareLinkService` in `paladin.data.v1`, next to `PresignService`,
since a link acts on one object. Resource name:
`tenants/{tenant}/shareLinks/{id}`.

```proto
service ShareLinkService {
  rpc CreateShareLink(CreateShareLinkRequest) returns (CreateShareLinkResponse);
  rpc GetShareLink(GetShareLinkRequest) returns (ShareLink) {
    option idempotency_level = NO_SIDE_EFFECTS;
  }
  rpc ListShareLinks(ListShareLinksRequest) returns (ListShareLinksResponse) {
    option idempotency_level = NO_SIDE_EFFECTS;
  }
  rpc RevokeShareLink(RevokeShareLinkRequest) returns (ShareLink) {
    option idempotency_level = IDEMPOTENT;
  }
}

message CreateShareLinkRequest {
  string object = 1;                      // object name; required
  google.protobuf.Duration ttl = 2;       // required, <= limits.share.max_ttl
  oneof download_ceiling {
    int64 max_downloads = 3;              // >= 1
    bool unlimited_downloads = 4;         // only true
  }
  repeated string source_ip_cidr = 5;
  string content_disposition = 6;         // attachment | inline; default attachment
  string note = 7;                        // free text, <= 256 chars
}

message CreateShareLinkResponse {
  ShareLink share_link = 1;
  string url = 2 [debug_redact = true];   // returned once, never again
}

message ShareLink {
  string name = 1;                        // tenants/{t}/shareLinks/{id}
  string object = 2;
  string created_by = 3;
  google.protobuf.Timestamp create_time = 4;
  google.protobuf.Timestamp expire_time = 5;
  optional int64 max_downloads = 6;
  int64 downloads = 7;
  ShareLinkState state = 8;               // ACTIVE, EXPIRED, EXHAUSTED, REVOKED, ORPHANED
  google.protobuf.Timestamp revoke_time = 9;
  string note = 10;
}
```

`ListShareLinks` takes a parent tenant, an optional collection or object, a
state filter, and the usual pagination. `ORPHANED` is a link whose object was
deleted, replaced or tainted.

The URL is shown only in the create response, like an API token's secret.
Lost links are revoked and made again.

`content_disposition` takes only `attachment` or `inline`; the server builds
the header itself with an RFC 6266 file name from the object key. `inline` is
refused for content types a browser runs (`text/html`, `image/svg+xml`,
`application/xhtml+xml`, JavaScript, XML) and those are always served as
`attachment`.

## Platform integration

| Area | Behaviour |
| --- | --- |
| Cedar | New actions `CreateShareLink`, `ListShareLinks`, `RevokeShareLink` on the object and collection. The context carries `ttl_seconds`, `max_downloads` and `unlimited`, so a policy can say "no link longer than 24 h". A capability caller also needs `share` in its `ops`, checked by `AssertCapabilityShare`. |
| Quotas and billing | A redemption charges `limits.share.charge_per_download` (unset: `capability.charge_per_request_amount`) against the link's budget, its ancestors' and the tenant's, once per download session; a tenant budget that cannot pay answers 503 and spends nothing. A tenant quota's `max_share_links_active` caps live links per tenant; absent, `limits.share.max_active` (default 1000). |
| Rate limits | Redemption is limited per link and per client IP, through the existing limiter (ADR-0046). A wrong secret counts against the IP. |
| Audit | Create and revoke are audited calls. Each redemption writes an audit row with link id, client IP, user agent and outcome (served, expired, exhausted, revoked, not found). |
| Events | `paladin.share_link.created`, `.revoked` and `.exhausted`. `paladin.share_link.downloaded` is opt-in (`eventtype.OptIn`), like charge events, because of its volume. |
| MCP | `paladin_list_share_links` and `paladin_revoke_share_link` join the bridge. Creating a link publishes data outside the tenant, so `paladin_create_share_link` is admin profile only, the same reasoning as `public_read`. |
| Console | A Share dialog on the object page (TTL, download limit, note, copy once). A Shares tab per collection and per tenant with state, downloads used of the limit, creator, expiry and Revoke. |
| SDKs | Go and Python wrappers for the four RPCs; `paladin.share(object, ttl, max_downloads)` returns the URL. |
| Tenant freeze | A frozen or trashed tenant answers 410 on every link; restore brings unexpired links back. |

## Security considerations

- **The link is a bearer secret.** Anyone who has it can download. That is
  the feature. The download limit, TTL, optional IP range and audit trail
  bound the damage of a leak.
- **Enumeration.** The secret is 256 bits and compared in constant time.
  Unknown id and wrong secret give the same 404, so ids cannot be probed.
- **Database leak.** Only `secret_hash` is stored. A leaked table yields no
  working URLs.
- **Redirect window.** The presigned URL a redemption returns can be reused
  or forwarded until `redirect_ttl` ends. The default of 60 s keeps that
  short. Each reuse is not counted.
- **Replaced content.** The link pins the object version it was made for.
  On a versioned collection an overwrite keeps that version, and the link
  goes on serving it; on an unversioned one the overwrite removes it, and the
  link goes `ORPHANED` instead of serving new bytes to an old recipient.
- **Separate origin.** The share host sets and reads no credential cookie,
  only the per-link download session, so the interstitial cannot reach a
  console or API session. Active content types are never served `inline`.
- **Download sessions.** A session token is a bearer secret for one link
  only, stored hashed, bound to the link's path and ended by the link's
  revocation. It lets its holder fetch the same object again for the session
  window without a charge; the window bounds that.
- **Previewers.** The POST interstitial for limited links stops chat
  unfurlers from spending downloads. Unlimited links accept that a previewer
  counts as a download.
- **Referrer leaks.** Both the interstitial and the redirect send
  `Referrer-Policy: no-referrer`, and the secret is never logged: access logs
  record the link id only.
- **Agents.** An agent cannot mint a link through MCP by default, so a prompt
  injection cannot exfiltrate an object through one.

## Acceptance criteria

- [x] A link with `max_downloads = 2` serves two POST redemptions and answers
  410 on the third, and `GetShareLink` reports `downloads = 2`,
  `state = EXHAUSTED`.
- [x] A GET on a limited link returns the interstitial and charges nothing.
- [ ] A revoked link answers 410 on the next redemption, with no wait on the
  replica that revoked it.
- [ ] An expired link answers 410; a wrong secret and an unknown id both
  answer 404 with identical bodies.
- [ ] On an unversioned collection, overwriting, deleting or tainting the
  object makes the link `ORPHANED` and answers 410.
- [x] On a versioned collection, an overwrite keeps the link serving the
  pinned version's bytes, and deleting that version orphans it.
- [ ] Moving the object to another store (storage migration) keeps its links
  `ACTIVE`.
- [ ] A 2 GB object downloaded with a forced reconnect after its presigned URL
  expired, resumed with `Range` through the share URL, charges one download.
- [x] Revoking a link ends its live download sessions on their next use.
- [ ] A link made under a capability keeps working after that capability
  expires, stops after it (or an ancestor) is revoked, and its downloads do
  not charge that capability.
- [x] The interstitial carries the CSP above; `inline` is refused for
  `text/html`; the share host sets no cookie other than the download session.
- [x] `HEAD` on a link charges nothing.
- [ ] A Cedar `forbid` on `CreateShareLink` refuses creation with
  `PERMISSION_DENIED`.
- [ ] A capability without `share` in `ops` cannot create a link; a
  capability caller cannot create a link wider than itself.
- [ ] Every redemption writes one audit row and one usage charge; the secret
  appears in no log line.
- [x] Concurrent redemptions never exceed `max_downloads` (a race test with
  50 parallel POSTs on a limit of 5).
- [x] The console can create, copy, list and revoke a link; Playwright covers
  the flow.
- [ ] `backend/docs/API.md` and ARCHITECTURE.md (storage calls) describe the
  feature.

Checked against the tests on 2026-12-18. A ticked criterion is pinned by a
test (`backend/internal/sharelink/redeem_test.go`,
`backend/tests/integration/share_links_redeem_test.go`,
`frontend/tests/e2e/share-links.spec.ts`). An unticked one has no test that
pins it, or pins only part of it: the wrong secret and the unknown id but not
the expiry answer, revocation through a parent but not expiry or charging, the
width check but not the `share` op, API.md but not ARCHITECTURE.md. Those are
tracked in [BACKLOG.md](../../BACKLOG.md#share-links-what-the-first-cut-leaves-out),
not here.

## Test plan

- Unit: secret generation and hashing, state derivation, caveat mapping from
  request to capability.
- Integration against SeaweedFS and MinIO: the full redeem path ending in a
  real presigned GET whose bytes match.
- Race: the concurrent ceiling test above, against Postgres.
- E2E: the console share flow in `specs/001-frontend-playwright-e2e`.

## Decisions

- **limes puts no ceiling on a capability's TTL.** `Issuer.Issue` (limes
  v1.0.0-rc.79) takes any positive TTL, defaulting to 15 min, and Paladin's
  capability API refuses only a TTL a `time.Duration` cannot hold. A 90-day
  link needs nothing from limes; `limits.share.max_ttl` (default 7 days, at
  most 90) is Paladin's own bound.

- **The link survives its creator.** Yes for a deleted user (the tenant owns
  the link); no for a revoked capability it was made under, through the
  explicit cascade. An expired one does not end it.
- **Redemption has its own host** (`share.public_url`), cookie-less apart from
  the per-link download session. A per-tenant custom domain can follow.
- **The interstitial applies to every client of a limited link.** API clients
  POST; `Accept` does not skip it.
- **Agents cannot create links in v1.** `paladin_create_share_link` stays
  admin profile only. A capped agent variant can follow behind a tenant
  setting.

## Rollout

1. Proto change and SDK regeneration (on the owner's machine, `task gen`).
2. Backend: tables and migration, share root, service, redemption handler on
   the share host with download sessions, cascade in the revocation
   listener, Cedar actions, audit and events. Behind `features.share_links` (default off).
3. Console: Share dialog and Shares tab.
4. MCP list and revoke tools; SDK helpers.
5. Turn the flag on in the dev cluster, then by default in the next release
   train.
