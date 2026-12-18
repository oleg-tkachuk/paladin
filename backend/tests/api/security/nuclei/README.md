# nuclei templates

Paladin's own [nuclei](https://github.com/projectdiscovery/nuclei) templates,
run through [`../run-nuclei.sh`](../run-nuclei.sh) with nuclei's community
exposure and misconfiguration templates at the tag pinned in
[`scripts/nuclei-templates.sh`](../../../../../scripts/nuclei-templates.sh).
Any finding fails. Two gates run them:

- the stack gate's `dast` phase (`backend/scripts/verify-stack.sh`, part of
  `task -t Taskfile.dev.yaml verify-deep`), against the data, iam, admin, MCP
  and ingest listeners;
- the e2e gate (`frontend/scripts/verify-e2e.sh`, the first slice in CI),
  after Playwright, against `front`: the console's origin, where the console
  and the session role answer as a browser reaches them.

Every template runs against every target; one that has nothing to probe there
(a session path on a plane, an RPC on the console) gets a 404 or a redirect to
the login page, and the templates read neither as a finding.

| Template | Finds |
| --- | --- |
| `debug-endpoints` | pprof, expvar, metrics, `.git`, env or config files, or a private key served |
| `security-headers` | an answer, success or error, without CSP `frame-ancestors 'none'`, nosniff, `X-Frame-Options` or `Referrer-Policy` |
| `cors` | a response readable by a foreign origin, the OAuth token endpoint and `/mcp` included |
| `jwt-alg-none` | an unsigned session token accepted by a plane or by `/mcp` |
| `csrf-connect` | `AuthService/Login` or `Revoke` run on a request a cross-site form or link can send |
| `trace-method` | `TRACE` echoing the request |
| `error-disclosure` | stack traces, panics, SQL errors or source paths in error answers |
| `share-origin` | the share host serving an RPC, or a share page without `no-store`, `noindex` or `no-referrer` |
| `credential-echo` | a storage key or the database password in an answer, a platform admin's `ListBackends` included |
| `session-csrf` | the session role signing in, out, switching tenant or forwarding an RPC on a foreign or missing `Origin`, or a foreign one behind a spoofed `X-Forwarded-Host` |
| `session-cookie` | a sign-in cookie without `HttpOnly`, `Secure`, `SameSite=Strict` or the `__Host-` prefix |
| `console-csp` | a console page whose `script-src` allows inline or eval'd script, any host, a scheme or `data:`, or with no `object-src 'none'` or `base-uri` |

The behaviour behind each is asserted in Go beside the code that has it
(`internal/middleware`, `internal/sharelink`, `internal/session`,
`frontend/server`, `tests/e2e/isolation_test.go`); these templates are the
scanner's view of the assembled stack, and catch a listener wired without it,
as the MCP server and both ingest listeners were without their security
headers.

## A template that never matches passes too

[`selfcheck.sh`](selfcheck.sh) runs every template against
[`flawed/`](flawed/main.go), a server with each flaw, and fails unless every
one matches; the dast phase runs it before it scans the planes, and it covers
the console templates too (the e2e gate has no Go to build the fixture). A new
template needs its flaw in `flawed/` in the same change.

Two templates read something a gate has to provide, and pass unread without
it: `credential-echo` needs an admin token that opens `ListBackends`, and
`session-cookie` a sign-in that succeeds. Each gate checks its one first.

## Running it by hand

Against a running stack (`task backend:test:stack` brings one up):

```
NUCLEI_SHARE_HOST=share.localhost:8083 NUCLEI_ADMIN_TOKEN=<platform-admin JWT> \
NUCLEI_COMMUNITY_TEMPLATES=$(scripts/nuclei-templates.sh /tmp/paladin-nuclei-templates) \
  backend/tests/api/security/run-nuclei.sh
```

`NUCLEI_TARGETS` overrides the four default plane URLs. For the console, point
it at `front` and name an account that signs in:

```
NUCLEI_TARGETS=http://localhost:3000 \
NUCLEI_LOGIN_SUBJECT=e2e-admin@local NUCLEI_LOGIN_PASSWORD=e2e-not-a-secret-2026 \
  backend/tests/api/security/run-nuclei.sh
```

The scan takes about two and a half minutes, nearly all of it the community
templates.
