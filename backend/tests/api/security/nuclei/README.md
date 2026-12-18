# nuclei templates

Paladin's own [nuclei](https://github.com/projectdiscovery/nuclei) templates.
The stack gate's `dast` phase (`backend/scripts/verify-stack.sh`, part of
`task -t Taskfile.dev.yaml verify-deep`) runs them through
[`../run-nuclei.sh`](../run-nuclei.sh) against the data, iam, admin and MCP
listeners, with nuclei's community exposure and misconfiguration templates at
the tag pinned in [`scripts/nuclei-templates.sh`](../../../../../scripts/nuclei-templates.sh).
Any finding fails.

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

The behaviour behind each is asserted in Go beside the code that has it
(`internal/middleware`, `internal/sharelink`, `tests/e2e/isolation_test.go`);
these templates are the scanner's view of the assembled stack, and catch a
listener wired without it, as the MCP server was without its security headers.

## A template that never matches passes too

[`selfcheck.sh`](selfcheck.sh) runs every template against
[`flawed/`](flawed/main.go), a server with each flaw, and fails unless every
one matches; the dast phase runs it before it scans the planes. A new
template needs its flaw in `flawed/` in the same change.

## Running it by hand

Against a running stack (`task backend:test:stack` brings one up):

```
NUCLEI_SHARE_HOST=share.localhost:8083 NUCLEI_ADMIN_TOKEN=<platform-admin JWT> \
NUCLEI_COMMUNITY_TEMPLATES=$(scripts/nuclei-templates.sh /tmp/paladin-nuclei-templates) \
  backend/tests/api/security/run-nuclei.sh
```

`NUCLEI_TARGETS` overrides the four default plane URLs. The scan takes about
two and a half minutes, nearly all of it the community templates.
