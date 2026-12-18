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
