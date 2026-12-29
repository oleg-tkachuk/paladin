# Security

What the backend enforces, and where. The scope and the known non-findings are
in [docs/security-model.md](../../docs/security-model.md); reporting a
vulnerability is in [SECURITY.md](../../.github/SECURITY.md).

## 1. Authentication

Every RPC carries one of four credentials. Each resolves to a `Principal` with
a kind, a tenant and a role set.

| Credential | Format | Issued by | Notes |
|---|---|---|---|
| User access token | JWT, ES256, one per audience (`paladin-data`, `paladin-admin`, `paladin-iam`) | `AuthService.Login`, `RefreshToken`, `ExchangeAudience`, `SwitchTenant` | signed by the `iam` role with the key at `auth.session_key_path`, the one role that holds it (ADR-0047); every other role verifies by the JWKS at `auth.jwks_url` |
| Refresh token | JWT, ES256, audience `paladin-iam` | `Login`, rotation in `RefreshToken` | stored by jti in `refresh_tokens`; rotation and reuse detection below |
| API token | opaque, `TokenPrefix` + random body (`internal/auth/api_token/format.go`) | `APITokenService.CreateAPIToken` | stored as a keyed SHA-256 digest; per-token rate limit counted where `middleware.rate_limit.backend` says (ADR-0046) |
| Capability token | JWT, `alg: Ed25519` (RFC 9864), `typ: at+jwt` (RFC 9068) under a `limes:` kid ([limes](https://github.com/oleg-tkachuk/limes)), or its Biscuit form; in `X-Paladin-Capability`, `Authorization: Capability <token>` or, for a key-bound one, `Authorization: DPoP <token>` | `CapabilityService.IssueCapability` | budgeted, delegable only by narrowing, revocable (a Biscuit copy can be revoked alone); a key-bound capability (`cnf.jkt`) also needs a DPoP proof; [limes](https://github.com/oleg-tkachuk/limes) |

For MCP clients, the api role serves an OAuth 2.1 authorization server under
`/oauth/*` ([ADR-0009](../../docs/adr/0009-oauth-authorization-server.md)) and
the mcp role validates its tokens as a resource server
([ADR-0008](../../docs/adr/0008-mcp-oauth-resource-server.md)). Those tokens
carry the audience `paladin-mcp`, which only `/oauth/authorize` issues and
every plane refuses; the mcp role exchanges one (RFC 8693, at `/oauth/token`)
for a token of the plane a tool calls
([ADR-0036](../../docs/adr/0036-the-mcp-server-is-its-own-audience.md)).

**Key-bound capabilities through MCP.** The bridge cannot sign a proof with
the agent's key, so it forwards an agent's key-bound capability only once the
agent has delegated it to the bridge. With `mcp.dpop_key` set the bridge holds
a key of its own, `paladin_get_bridge_key` returns its thumbprint, and the
agent calls `CapabilityService.DelegateCapability` itself, with its own proof and the
share op, naming that thumbprint as `confirmation_jkt`. The child goes to the
bridge in `X-Paladin-Capability`, and the bridge proves possession on every
call it forwards. The bridge is then the child's holder: a copy of the child
works through the bridge and nowhere else. Proof ids are recorded in pgstore's
`limes.dpop_seen_proofs` table, shared by every replica
(`pgstore.ReplayCache`), at most
`dpop.DefaultReplayEntriesPerHolder` (1000) live per holder — the capability
the proof is presented with — each for `dpop.DefaultWindow` (one minute), so
one delegated child is refused past roughly 1000 key-bound calls a minute.

**Refresh-token rotation.** Every rotation supersedes the presented token and
mints a successor in the same family. Presenting a superseded token is:

- inside the 30-second supersession grace: a race between two requests; the
  loser is told `Aborted` and derives an access token with `ExchangeAudience`;
- within 10 minutes, if the successor was never presented: a rotation whose
  response was lost; the successor is re-issued (same jti);
- otherwise: a replay; the whole family is revoked and an
  `iam.RefreshTokenReuseDetected` audit entry is written.

The OAuth Authorization Server's endpoints are plain HTTP, outside the audit
interceptor, and write their own rows for each change to who may reach the
platform, each naming the client as `oauthClients/<client_id>`:
`iam.OAuthClientRegistered` (dynamic registration; no actor), and
`iam.OAuthConsentGranted`, `iam.OAuthConsentDenied` (by the user, before it
signs in, or by policy) and `iam.OAuthGrantRedeemed` (the grant's first
tokens). Refreshing a grant and exchanging its token write none, as a
console session's refresh writes none.

Logout and reuse detection clear `superseded_at`, so a deliberately ended
session is never covered by either window (`internal/api/iam/v1/authh`).

Passwords are bcrypt hashes (`internal/auth/password.go`).

## 2. Authorization and isolation

Applied in order on every request:

1. **Cedar policy.** Platform defaults in [`backend/policies/`](../policies/),
   tenant policies in the database. Authoring guide:
   [cedar-authoring.md](cedar-authoring.md).
2. **Scope.** A principal's scopes (`tenant:`, `backend:`, `bucket:`,
   `collection:`; `internal/auth/scope.go`) narrow what it reaches, and a
   capability's caveats narrow further: an operation set, resource prefixes or
   URIs, source CIDRs, request and budget ceilings, tainted-object reads and a
   required idempotency key (limes's `Caveats`).
3. **Row-level security.** Tenant tables are `FORCE ROW LEVEL SECURITY`. The
   runtime role `paladin_app` is `NOBYPASSRLS`; each transaction sets
   `paladin.tenant_id` (or `paladin.cross_tenant` for an authorised
   cross-tenant read) and a missing setting yields zero rows. Background jobs
   use a separate BYPASSRLS pool. Roles: [db-roles.md](db-roles.md).

The tenant comes from the credential, never from a request header. The one
header that names a tenant, `X-Tenant-Id`, is a disambiguation hint for
`AuthService.Login`, which still requires the password. There is no switch
that relaxes this: a request naming another tenant is refused, or for a
platform admin acted on and audited (ADR-0022), unconditionally.

## 3. Storage

- **Presigned URLs.** Clients never receive storage credentials. The api plane
  signs SigV4 URLs for single objects. A URL cannot be revoked before it
  expires, so its lifetime is policy: `put_ttl`, `get_ttl` and `part_ttl`
  under `limits.presign` are the defaults, and a caller asking for more than
  `max_ttl` (at most 168h, the SigV4 ceiling) is refused with
  `InvalidArgument` rather than shortened.
- **Server-side encryption.** Per backend, `storage.backends.<name>.sse.type`
  selects none, `AES256` or `aws:kms` (with `sse.key_id`); the S3 adapter sets
  it on writes.

## 4. Input validation

- **Request shape.** Connect handlers run behind a `protovalidate` interceptor
  (`internal/middleware/validate.go`); a request violating its
  `buf.validate` rules is refused with `InvalidArgument` before the handler.
- **Upload limits.** Every path that creates an object — UploadObject,
  multipart, copy, batch copy — is admitted by one policy
  (`internal/uploadpolicy`). `limits.max_object_size` bounds a single PUT or
  POST, `limits.max_multipart_size` an object assembled from parts, and
  `min_part_size`, `max_part_size` and `max_parts` decide the part plan.
  `limits.allowed_content_types` (empty accepts any; parameters are ignored)
  refuses other media types. A bucket's constraints narrow all of these —
  never widen them — and may also require a checksum algorithm and cap the
  bucket's presign TTLs. Constraints no upload could satisfy are refused when
  the bucket is created.

## 5. Secret Management

At boot the `K8sSecretResolver` reads the pod's ServiceAccount token and
resolves every `*_secret` / `*_ref` field in the config to its plaintext
value in-memory, then clears the ref. The resolvable references are:

- `datastores.postgres.password_secret` (runtime role),
  `migrate_password_secret` (DDL role), `reaper_password_secret` (cross-tenant
  DML role) and `replica.password_secret` (when the replica is enabled)
- `bootstrap.admin.password_secret` (when the step is enabled)
- `storage.backends.<name>.auth.{access_key,secret_key,session_token}_secret`
- `api_token.hmac_key_secret` — the server-side key of the API-token digest
- `runtime.health_snapshot_token_secret` — the `/system/health.json` token
- `ingest.webhook.shared_secret_ref` — the storage-event webhook HMAC key
- `capability.dpop_nonce.key_secret` — the key that signs DPoP server nonces
- `mcp.dpop_key_secret` — the bridge's own DPoP key
- `mcp.oauth.exchange.client_secret_ref` and
  `auth.oauth.seed_clients[].client_secret_ref` — OAuth client secrets

Each role resolves only the references its own code reads
(`internal/config/roles.go`). For the shared dependencies that is what the
role builds (`config.Role.Builds`): the API-token pepper and the DPoP nonce
key reach the roles that verify tokens (api, iam, admin), and the storage
backends' credentials the roles that move objects (api, admin, worker,
ingest). The chart gives each role's service account
a Role naming exactly those Secrets (`files/role-secrets.json`, ADR-0047); a
name a role reads and its Role lacks surfaces as a **403 at boot**, not a
silent skip. The session signing key is not among them: it is a file mounted
into the `iam` role alone (`auth.sessionKey`), which no Role names.
Out-of-cluster (no SA token) the resolver no-ops and inline values are used
instead. An inline value and its `*_secret` reference (`password` /
`password_secret`, and the webhook's inline vs ref) are mutually exclusive —
setting both is a startup error.

### Secrets event sinks name

A tenant writes its own sink config, so a `k8s:` reference in it is held to
`runtime_secrets.namespace` when that is set, and to the Secrets the operator
assigned to that tenant by the annotation `paladin.io/sink-tenants` (tenant
ids, separated by commas). A Secret without the annotation serves no sink; a
refused reference and a missing one get the same answer.

For the same reason a delivery dials only public addresses and the networks in
`dispatcher.sinks.allowed_networks` (`internal/netguard`), checked on the
resolved address as the connection is made.

### SealedSecrets (kubeseal) runbook

For prod-class clusters keep no key material inline in Helm values. Seal each
secret with [Bitnami SealedSecrets](https://github.com/bitnami-labs/sealed-secrets)
so the encrypted form is safe to commit to git; the controller unseals it into a normal Secret in the
namespace, which the resolver then reads.

Seal a value with `kubeseal --raw` (scoped to the target namespace + Secret
name, so it can't be reused elsewhere):

```bash
# 1. Session signing key (ES256, ADR-0047) → Secret paladin-session-key,
#    key `session-key.pem`
openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 | kubeseal --raw \
  --namespace paladin --name paladin-session-key \
  --scope strict --from-file=/dev/stdin
# → paste the ciphertext into the SealedSecret's spec.encryptedData["session-key.pem"]

# 2. Ingest webhook HMAC → Secret paladin-ingest-hmac, key `secret`
printf '%s' "$WEBHOOK_HMAC" | kubeseal --raw \
  --namespace paladin --name paladin-ingest-hmac \
  --scope strict --from-file=/dev/stdin
```

Then in the prod overlay mount the session key and reference the other by
`*_ref` (see `values-prod.yaml`); the chart's per-role Roles name what each
role reads:

```yaml
auth:
  sessionKey:
    existingSecret: paladin-session-key
config:
  ingest:
    webhook:
      shared_secret_ref: { name: paladin-ingest-hmac, key: secret }
```

The same pattern applies to the Postgres, bootstrap-admin, and storage
credential Secrets — seal each and reference it by `*_secret`. The SealedSecrets controller and the sealed YAML live outside this
repository.

## 6. Bootstrap admin (ArgoCD-style)

A fresh install has no users. The chart's bootstrap Job provisions a platform
admin from a Kubernetes Secret, the way ArgoCD's `argocd-initial-admin-secret`
works. Both switches are on in the chart by default: `bootstrap.admin.enabled`
(the chart creates the Secret) and `config.bootstrap.admin.enabled` (the Job
runs the step). A GitOps install that ships its own Secret sets the first to `false`.

The Helm chart **creates the Secret itself** — operators don't pre-create
it. The password is resolved by the same `K8sSecretResolver` that handles
the postgres password, so there is no env-var or `secretKeyRef` on the
deployment.

### Install (auto-generated password)

```bash
helm install paladin ./deploy/chart

# Retrieve the auto-generated password:
kubectl get secret paladin-bootstrap-admin -n paladin \
  -o jsonpath='{.data.password}' | base64 -d
```

The chart picks one of three values for the Secret content, in priority
order:

1. **Existing Secret in the namespace** — preserved as-is (`lookup` +
   `helm.sh/resource-policy: keep`). Helm upgrades don't rotate it.
2. **Operator-supplied** via `--set bootstrap.admin.password=…`. Use
   `--set-file` to read from disk and keep it out of shell history.
3. **Auto-generated** 24-char `randAlphaNum` (default).

### Install with an explicit password

```bash
echo -n "$NEW_PASSWORD" > /tmp/admin.pw
helm install paladin ./deploy/chart \
  --set-file bootstrap.admin.password=/tmp/admin.pw
shred -u /tmp/admin.pw
```

### What the boot step does

The `bootstrap` subcommand runs as a `pre-install,pre-upgrade` hook Job after
the migrate Job (hook weight `10` against `0`), before the Deployments roll
out. It calls
[`internal/bootstrap.EnsureAdmin`](../internal/bootstrap/admin.go), which:

1. Reads `cfg.Bootstrap.Admin.Password`. In-cluster the value is filled
   by `K8sSecretResolver` from the Secret coordinates in
   `bootstrap.admin.password_secret`. Locally the operator may set
   `bootstrap.admin.password` inline (debug mode only).
2. Creates the dedicated tenant (`platform` by default) if absent.
   Tagged `managed_by=paladin-bootstrap` for grep-ability.
3. Hashes the password with bcrypt and inserts the `admin` user into
   `users` with role `platform.admin` (cross-tenant via Cedar).
4. Writes an audit entry under action `iam.bootstrap_admin.create`.

The step is **idempotent**: subsequent runs see the user already exists
and skip (logged at INFO).

### Password rotation

```bash
# 1. Patch the Secret in place — operator-controlled value:
kubectl patch secret paladin-bootstrap-admin -n paladin \
  -p '{"data":{"password":"'"$(printf '%s' "$NEW_PASSWORD" | base64)"'"}}'

# 2. Trigger the boot step to rotate via a one-shot upgrade:
helm upgrade paladin ./deploy/chart \
  --reuse-values \
  --set config.bootstrap.admin.force_reset=true

# 3. After the rollout completes, flip the flag back so the bootstrap Job
#    doesn't re-hash on every upgrade (logged WARN; harmless but noisy):
helm upgrade paladin ./deploy/chart \
  --reuse-values \
  --set config.bootstrap.admin.force_reset=false
```

The rotation path writes audit `iam.bootstrap_admin.reset` and logs a
WARN with the user_id. The same flow handles "I lost the admin password"
DR scenarios.

### Threat model notes

- The bootstrap password is **never** stored in YAML or in Helm release
  values when auto-generated — only in the Secret in etcd. The
  `password` value is empty by default; the chart populates the Secret
  body with `randAlphaNum` at template-render time.
- `helm.sh/resource-policy: keep` on the Secret protects the admin
  credential from being deleted by `helm uninstall`. Removing the user
  requires explicit `kubectl delete secret`.
- `force_reset=true` rotates `password_hash` but does **not** revoke
  existing refresh tokens for the admin. Operators MUST also call
  `AuthService.Revoke` (or wait out the TTL) if they suspect compromise.
- The admin user is regular thereafter — it can be deleted, renamed via
  `UpdateUser`, or have its password rotated through `ChangePassword`.
  The bootstrap step doesn't enforce its continued existence.
