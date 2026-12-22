# ADR-0053: A share link is a capability behind a secret URL

- **Status:** Accepted 2026-12-16. Implemented behind
  `features.share_links`, per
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
   holds the object, its pinned version, the creator, the secret's hash and
   the capability id. The capability holds the limits: `ops = [get]`, one
   `resource_uri`, `max_requests` as the download limit, the expiry and an
   optional `source_ip_cidr`. It is never returned to the caller.
2. **Its parent is the tenant's share root, not the caller.** A charge
   debits every ancestor, so a link delegated from its creator would spend
   the creator's budget on each download and die with the creator's
   short-lived capability. The server checks at create time that the link is
   no wider than the caller, records the caller's capability as
   `parent_capability_id`, and revokes the link when that capability or an
   ancestor is revoked (explicit cascade from the revocation listener).
3. **The URL carries an opaque id and a secret, not the token.**
   `https://<share host>/s/<id>.<secret>`, 32 random bytes, stored as
   SHA-256 only. Unknown id and wrong secret answer the same 404. The share
   host is its own origin and carries no credential cookie, because it
   serves HTML.
4. **Redemption is a Paladin call that ends in a presigned GET.** The `api`
   role checks the row and the capability, charges one request atomically,
   and answers 302 to a presigned GET with a 60 s default TTL. Bytes never
   pass through Paladin.
5. **One download is one session.** A charging redemption sets a download
   session cookie for that link (30 min default). Redemptions inside the
   session, such as a `Range` resume after the presigned URL expired, are
   redirected again without a charge.
6. **A limited link charges only on POST.** A GET returns a page with a
   Download button, so link previewers do not spend downloads.
7. **A link pins its object version.** It pins Paladin's version id, not the
   store's ETag, which can change when an object moves between stores. A
   deleted or tainted version, or an overwrite on an unversioned collection,
   makes the link `ORPHANED` and answers 410. Since
   [ADR-0054](0054-every-object-version-owns-its-bytes.md) (stage 5b) a
   redemption presigns the pinned version's own key, so the link keeps
   serving it after a newer version becomes current; an object in the trash
   orphans it, and a restore does not revive it.
8. **Agents cannot mint links by default.** The MCP bridge offers list and
   revoke; create stays in the admin profile.

## Consequences

- Revocation is exact for new redemptions and ends download sessions on
  their next use, but not a presigned URL already returned, which lives until
  its redirect TTL ends.
- Each tenant gains one server-held share root capability.
- A deployment that enables share links must route a second hostname to the
  `api` role.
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
- **Delegating from the creator's capability.** Narrowing for free, but
  couples every download to the creator's budget and lifetime.
- **Redemption on the API host.** One hostname fewer, but puts an HTML page
  on the origin that carries API and console sessions.
- **Proxying the bytes through Paladin.** Exact counting and revocation,
  but breaks the rule that Paladin never relays object bytes.
