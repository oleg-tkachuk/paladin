# Feature Specification: Share Links

**Feature Branch**: `005-share-links`

**Created**: 2026-12-16

**Status**: Approved, not started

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

The capability is issued by the server on the caller's behalf, never returned
to the caller, and its parent is the caller's own credential when that is a
capability. `Issuer.Delegate` then refuses a link wider than its creator,
which keeps the caveat model whole.

### Data model

A new table `share_links`: `id` (UUIDv7), `tenant_id`, `object_id`, `etag`,
`capability_id`, `secret_hash`, `created_by`, `created_at`, `expires_at`,
`content_disposition`, `note`, `revoked_at`, `revoke_reason`. Downloads used
are read from the capability's request counter, not stored twice.

### The URL

`https://<api host>/s/<id>.<secret>`, where the secret is 32 random bytes in
base64url. Only its SHA-256 is stored, so a database read does not yield
working links. The URL never carries the capability token itself: a Biscuit
is too long for a URL and would leak its caveats.

### Redemption

The `api` role serves `GET /s/{id}.{secret}` outside Connect RPC:

1. Look up the row by `id` and compare the secret hash in constant time.
   Unknown or wrong gives 404, the same answer for both.
2. Revoked, expired or exhausted gives 410 Gone. The object deleted, tainted
   or with a different `etag` also gives 410.
3. Charge one request against the capability atomically. A charge refused at
   the ceiling is 410.
4. Answer 302 to a presigned GET with a TTL of `limits.share.redirect_ttl`
   (default 60 s), `Content-Disposition: attachment` with the object's file
   name, and `Cache-Control: no-store`.

When the link has a download limit, a GET first returns a small HTML page
with a Download button that POSTs to the same path. Only the POST charges.
This keeps chat and mail link previewers from spending downloads. A link with
no limit redirects on GET.

### Revocation

`RevokeShareLink` sets `revoked_at` and revokes the capability. Redemption
checks both, so a revoke is visible at once on the row and within the
ADR-0037 window everywhere else. A presigned URL already handed out keeps
working until its `redirect_ttl` ends: that is the stated limit of
revocation. Trashing the tenant, deleting the object or revoking the
creator's parent capability (cascade) also ends the link.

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
  string content_disposition = 6;         // default: attachment; filename=<key>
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

## Platform integration

| Area | Behaviour |
| --- | --- |
| Cedar | New actions `CreateShareLink`, `ListShareLinks`, `RevokeShareLink` on the object and collection. The context carries `ttl_seconds`, `max_downloads` and `unlimited`, so a policy can say "no link longer than 24 h". A capability caller also needs `share` in its `ops`, checked by `AssertCapabilityShare`. |
| Quotas and billing | A redemption is metered as a download of the object's size, the same as `PresignDownload`. A new quota `share_links_active` caps live links per tenant (default 1000). |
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
- **Replaced content.** The link pins the `etag` it was made for. If the
  object is overwritten, the link goes `ORPHANED` instead of serving new
  bytes to an old recipient.
- **Previewers.** The POST interstitial for limited links stops chat
  unfurlers from spending downloads. Unlimited links accept that a previewer
  counts as a download.
- **Referrer leaks.** Both the interstitial and the redirect send
  `Referrer-Policy: no-referrer`, and the secret is never logged: access logs
  record the link id only.
- **Agents.** An agent cannot mint a link through MCP by default, so a prompt
  injection cannot exfiltrate an object through one.

## Acceptance criteria

- [ ] A link with `max_downloads = 2` serves two POST redemptions and answers
  410 on the third, and `GetShareLink` reports `downloads = 2`,
  `state = EXHAUSTED`.
- [ ] A GET on a limited link returns the interstitial and charges nothing.
- [ ] A revoked link answers 410 on the next redemption, with no wait on the
  replica that revoked it.
- [ ] An expired link answers 410; a wrong secret and an unknown id both
  answer 404 with identical bodies.
- [ ] Overwriting, deleting or tainting the object makes the link `ORPHANED`
  and answers 410.
- [ ] A Cedar `forbid` on `CreateShareLink` refuses creation with
  `PERMISSION_DENIED`.
- [ ] A capability without `share` in `ops` cannot create a link; a
  capability caller cannot create a link wider than itself.
- [ ] Every redemption writes one audit row and one usage charge; the secret
  appears in no log line.
- [ ] Concurrent redemptions never exceed `max_downloads` (a race test with
  50 parallel POSTs on a limit of 5).
- [ ] The console can create, copy, list and revoke a link; Playwright covers
  the flow.
- [ ] `backend/docs/API.md` and ARCHITECTURE.md (storage calls) describe the
  feature.

## Test plan

- Unit: secret generation and hashing, state derivation, caveat mapping from
  request to capability.
- Integration against SeaweedFS and MinIO: the full redeem path ending in a
  real presigned GET whose bytes match.
- Race: the concurrent ceiling test above, against Postgres.
- E2E: the console share flow in `specs/001-frontend-playwright-e2e`.

## Open questions

- [ ] Does limes allow a capability TTL of up to 90 days, or does
  `limits.share.max_ttl` need its own ceiling below the limes maximum?
- [ ] Should the link survive its creator? Proposed: yes for a deleted user
  (the tenant owns the link), no for a revoked parent capability (cascade).
- [ ] Should the redemption host be the `api` host or a separate `share`
  hostname, so a tenant can put it behind its own domain?
- [ ] Is the POST interstitial acceptable for API clients, or should
  `Accept: application/octet-stream` skip it?
- [ ] Should `paladin_create_share_link` be allowed to agents with a hard cap
  (for example 1 h and 1 download) instead of admin only?

## Rollout

1. Proto change and SDK regeneration (on the owner's machine, `task gen`).
2. Backend: table and migration, service, redemption handler, Cedar actions,
   audit and events. Behind `features.share_links` (default off).
3. Console: Share dialog and Shares tab.
4. MCP list and revoke tools; SDK helpers.
5. Turn the flag on in the dev cluster, then by default in the next release
   train.
