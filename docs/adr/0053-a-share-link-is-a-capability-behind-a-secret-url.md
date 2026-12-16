# ADR-0053: A share link is a capability behind a secret URL

- **Status:** Proposed 2026-12-16. Implementation pending; the plan is
  [specs/005-share-links](../../specs/005-share-links/spec.md).
- **Related:** [ADR-0014](0014-canonical-resource-names.md) (object names),
  [ADR-0027](0027-public-collections.md) (published content),
  [ADR-0037](0037-revocation-answers-cached-by-the-signal.md) (revocation
  window), [ADR-0038](0038-a-capability-does-what-its-caveats-allow.md)
  (caveats), [ADR-0046](0046-rate-limits-off-the-request-path.md) (rate
  limits).

## Context

The only way to give one object to someone without a Paladin credential is
`PresignDownload`. The store signs that URL, so Paladin cannot revoke it,
count its uses or audit who opened it, and SigV4 caps its lifetime at 7 days.
Public collections publish whole buckets and are the wrong tool for one file
handed to one recipient.

limes already provides what such a link needs: expiry, a request ceiling,
an IP range caveat, revocation with cascade, and a usage counter.

## Decision

1. **A share link is a row that points at a capability.** `share_links`
   holds the object, its `etag`, the creator, the secret's hash and the
   capability id. The capability holds the limits: `ops = [get]`, one
   `resource_uri`, `max_requests` as the download limit, the expiry and an
   optional `source_ip_cidr`. It is never returned to the caller, and when
   the caller is a capability it is delegated from it, so a link is never
   wider than its creator.
2. **The URL carries an opaque id and a secret, not the token.**
   `/s/<id>.<secret>`, 32 random bytes, stored as SHA-256 only. Unknown id
   and wrong secret answer the same 404.
3. **Redemption is a Paladin call that ends in a presigned GET.** The `api`
   role checks the row and the capability, charges one request atomically,
   and answers 302 to a presigned GET with a 60 s default TTL. Bytes never
   pass through Paladin.
4. **A limited link charges only on POST.** A GET returns a page with a
   Download button, so link previewers do not spend downloads.
5. **A link pins its object.** A deleted, tainted or overwritten object
   makes the link `ORPHANED` and answers 410.
6. **Agents cannot mint links by default.** The MCP bridge offers list and
   revoke; create stays in the admin profile.

## Consequences

- Revocation is exact for new redemptions but not for a presigned URL
  already returned, which lives until its redirect TTL ends.
- Every download costs a Paladin call, so a link is not CDN-cacheable.
- The `api` role gains a non-Connect HTTP path, with its own rate limits and
  audit rows per redemption.
- A share link's lifetime is bounded by what limes accepts for a capability,
  not by SigV4.

## Alternatives considered

- **A long-lived presigned URL.** Cannot be revoked, counted or audited,
  and is capped at 7 days.
- **The Biscuit in the URL.** Too long for a URL, exposes its caveats, and
  turns a log line into a working token.
- **Proxying the bytes through Paladin.** Exact counting and revocation,
  but breaks the rule that Paladin never relays object bytes.
