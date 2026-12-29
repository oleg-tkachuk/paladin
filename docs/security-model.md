# Security model

What is in scope for a security report, what is deliberately not a finding,
and where the load-bearing pieces are. How to report is in
[SECURITY.md](../.github/SECURITY.md).

## Scope

The interesting attack surface, roughly in order of how much we care:

- **Authorisation** — anything that lets a principal act outside its
  tenant, escalate its role set, or bypass a Cedar policy decision.
- **Capability tokens** — forging, replaying past revocation, delegating
  wider than the parent, or spending past a budget ceiling.
- **Tenant isolation** — reading or writing another tenant's rows,
  objects, audit records or metrics. Postgres row-level security is a
  primary control here, so an RLS bypass is in scope even without a
  demonstrated data leak.
- **Authentication** — JWT validation, API-token verification, the OAuth
  authorisation server, the MCP resource server, and the console's session
  role.
- **Object storage** — presigned URL scope, bucket routing, and anything
  that lets one tenant's key resolve to another tenant's bytes.
- **Supply chain** — the published container images and Helm charts.

## Not vulnerabilities

These are known, deliberate, and documented; reports about them will be
closed with a pointer here.

- **Credentials committed to this repository.** `backend/configs/*.yaml`,
  the `values-local.yaml` chart overlays and the e2e fixtures ship working
  development credentials on purpose, so a clone runs. They are public by
  design. The backend refuses to start with any of them outside an
  allow-listed disposable environment — see
  `backend/internal/config/weak_secrets.go`. A report that a default
  credential is publicly readable is not a finding; a report that the gate
  can be evaded is.
- **A presigned URL leaves no audit row.** `DownloadObject`,
  `PresignDownload` and `PresignPart` are access, not change: the audit log
  records every data-plane write, and these three only hand back a URL. Each
  is still counted in the presign metrics.
  `features.authz_decision_log`, off as shipped, samples who was allowed or
  refused such reads for policy replay (ADR-0055); it is not an audit trail.
- Missing security headers, cookie flags or TLS settings on a stack
  brought up by `task stack:up`. The compose stack is a development
  convenience and is not hardened; report these against the Helm charts,
  which are the deployment path we intend people to use.

## Controls a report should know about

- **Client address.** Each listener resolves the client from `real_ip_header`
  only when the TCP peer is in `trusted_proxies`, walking the chain from the
  right; the leftmost entry a client writes is never taken. That address is
  Cedar's `context.ip`, the `SourceIPCIDR` check of a capability, the login
  rate limiter's key and the audit source. The chart trusts the private
  ranges by default, so a client inside them can name its own address; that
  is a configuration choice documented in
  [configuration.md](configuration.md#client-address-behind-proxies), not a
  finding.
- **Credentials at rest.** Fields that carry a credential are marked
  `debug_redact` in the protos. They are cleared before a request is written
  to the audit log, before a response is stored for idempotent replay, and a
  repeated idempotency key for a credential-bearing response is answered with
  `AlreadyExists` rather than replayed. A signed download or part URL is not
  stored for replay at all. Broker URLs are logged with their
  password masked. A credential that still reaches storage or a log is in
  scope.
- **MCP write access.** The MCP bridge has no transport-level read-only
  switch, and none is planned. What an agent can change through it is
  decided where every other caller's writes are: the token it presents (its
  scopes and roles), the Cedar policy, and any capability caveats, all
  enforced by the plane the bridge forwards to. On top of that the bridge
  narrows its tool catalogue — a profile per transport, then
  `DefaultAlwaysDeny`, which wins over every profile — but that is catalogue
  hygiene, not authorisation (`backend/internal/mcp/profile.go`). The
  `read_only` profile offers no write tool and `agent_safe` only the object
  writes it names, which `TestLifecycleWritesStayAdminOnly` holds; capability
  and API-token issuance, user management and policy rewrites are denied in
  every profile unless an operator replaces the list with `mcp.always_deny`.
  A tool appearing in a profile is therefore not a finding when the
  caller's own policy permits the RPC; a write that lands without that
  permission is.
- **Console session.** The browser holds no token (ADR-0048). The session
  role keeps the refresh token in the `__Host-paladin_session` cookie —
  `httpOnly`, `Secure`, `SameSite=Strict` (`backend/internal/session`) — and
  attaches each plane's access token to the calls it forwards; it never
  forwards the IAM procedures that hand out tokens. A state-changing call
  must carry an `Origin` naming the host it arrived on or one of
  `session.console_origins`. An XSS in the console can act through the cookie
  while the page is open, but cannot read a token; `localStorage` holds UI
  preferences. The session role must be reached only through a proxy that
  replaces a client-sent `X-Forwarded-For` and `X-Forwarded-Host`; its
  NetworkPolicy admits only the ingress controller, and the admin role for its
  health.
- **Policy layers.** Built-in, tenant, bucket and collection policies are
  joined in that order; a `forbid` in any layer wins. A layer that does not
  parse freezes its scope except for its own repair. See
  [cedar-authoring.md](../backend/docs/cedar-authoring.md).

## Where to start

If you are looking for where to start, these are the load-bearing pieces:

- [`docs/adr/0010-capability-as-establishing-credential.md`](adr/0010-capability-as-establishing-credential.md)
  — what a capability is allowed to establish on its own.
- [`docs/adr/0012-machine-principals-may-delete-their-own-objects.md`](adr/0012-machine-principals-may-delete-their-own-objects.md)
  — the deliberate widening of machine-principal authority, and its limits.
- [`docs/adr/0008-mcp-oauth-resource-server.md`](adr/0008-mcp-oauth-resource-server.md)
  and [`0009-oauth-authorization-server.md`](adr/0009-oauth-authorization-server.md)
  — the token-issuing surfaces.
- [limes](https://github.com/oleg-tkachuk/limes) — the capability primitive
  itself, including its threat model.
