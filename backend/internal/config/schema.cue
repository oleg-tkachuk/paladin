// CUE schema for the Paladin YAML config. Defaults defined here are applied at
// load time before validation, so any field omitted from the YAML lands at
// the value declared as `*<default>` below.
//
// Keep this file in sync with internal/config/types.go — every Go field
// must have a matching schema entry, otherwise the koanf merge silently
// drops unknown values.

app: {
  name: string
  // Every name the code gives meaning to: weak_secrets.go's disposableEnvs,
  // build_capability.go's ephemeralKeyEnvs, and the two real environments.
  env:  "local" | "dev" | "development" | "test" | "ci" | "e2e" | "staging" | "prod" | *"local"
}

logger: {
  level:              "debug" | "info" | "warn" | "warning" | "error" | "dpanic" | "panic" | "fatal" | *"info"
  format:             "console" | *"json"
  development:        bool | *false
  disable_caller:     bool | *false
  disable_stacktrace: bool | *false
  sampling: {
    enabled:    bool | *false
    initial:    int  | *100
    thereafter: int  | *100
  }
  // fields default to app.name / app.env so the operator only overrides them
  // when the structured-log dimensions must differ from the service identity
  // (rarely true).
  fields: {
    service: string | *app.name
    env:     string | *app.env
  }
}

otel: {
  enabled:  bool | *false
  endpoint: string | *""
  protocol: "grpc" | "http" | *"http"
  insecure: bool | *true
  // How metrics leave the process. "otlp" pushes to endpoint; "prometheus"
  // exposes /metrics for a scraper to pull; "none" is traces only. Defaults
  // to otlp so an existing config keeps its behaviour.
  metrics_exporter: "otlp" | "prometheus" | "none" | *"otlp"
  // Where the Prometheus endpoint listens when metrics_exporter is
  // "prometheus". Plain HTTP on a port of its own — see the field comment in
  // config/types.go for why it is not a path on the API planes.
  metrics_addr: string | *"0.0.0.0:9095"
  resource: {
    "service.name":           string | *app.name
    "deployment.environment": string | *app.env
  }
}

// Runtime holds process-wide HTTP-server settings shared across every
// role's listener. Per-listener address / timeouts / TLS live under
// the per-service blocks (api / admin / worker). Renamed from
// `server` to disambiguate from `api.server` / `admin.server`.
runtime: {
  mode:                  "debug" | "test" | *"release"
  shutdown_timeout:      =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"20s"
  log_probes:            bool | *false
  // Shared secret gating /system/health.json. Empty → open (dev).
  health_snapshot_token: string | *""
  // The same token from a Secret, resolved at boot; exclusive with the above.
  health_snapshot_token_secret?: #SecretRef
}

// #LocalDataPort is the data plane's port when the binary runs on the host
// with these defaults. 8083, not 8080: another local service owns 8080 on
// the same machine. The data listener and mcp.upstreams.data_url both derive
// from it so the two cannot drift. Containers are unaffected — the chart
// (deploy/chart/values.yaml) and configs/compose.yaml pin 8080 explicitly.
#LocalDataPort: 8083

// API role — the binary started by `serve api`. Hosts the data and
// iam Connect listeners.
api: {
  server: {
    data: #HTTPServer & {addr: string | *"0.0.0.0:\(#LocalDataPort)"}
    iam:  #HTTPServer & {addr: string | *"0.0.0.0:8085"}
  }
}

// Admin role — `serve admin`. Single listener.
admin: {
  server: #HTTPServer & {addr: string | *"0.0.0.0:8090"}
  tenants: {
    // How long a trashed tenant waits before the admin API surfaces it for
    // purge (Tenant.purge_eligible_at). Surfaced only — nothing purges on
    // its own. Must be positive (checked in Validate).
    trash_retention: =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"720h"
    // A slug a trashed or purged tenant held is never given to another
    // tenant: Cedar, tokens, policies and clients name tenants by slug. false
    // lets a new tenant take it once its tenant is trashed or purged.
    reserve_slugs: bool | *true
    // How long a purged tenant's slug stays reserved before the worker
    // releases it. Absent: until an operator releases it. Must be positive
    // and no shorter than the longest token naming a tenant by slug
    // (checked in Validate).
    slug_reservation_period?: =~"^[0-9]+(ns|us|ms|s|m|h)$"
  }
  // The roles SystemService.GetPlatformHealth reads, each at its health
  // listener. The chart lists every role it deploys.
  health: {
    roles: [...#AdminHealthRole] | *[]
    timeout: =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"5s"
    ca_path: string | *""
  }
}

// One role GetPlatformHealth reads; a definition, so an unknown key is refused.
#AdminHealthRole: {
  name: =~"^[a-z][a-z0-9-]*$"
  url:  =~"^https?://"
}

#HTTPServer: {
  addr:                 string
  // Doubles as the TLS handshake deadline — Go derives that from
  // ReadHeaderTimeout when it is set — so this bounds a slow handshake as
  // well as a slow header. See the chart values for why 5s was not enough.
  read_header_timeout:  =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"15s"
  read_timeout:         =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"30s"
  write_timeout:        =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"30s"
  idle_timeout:         =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"90s"
  max_header_bytes:     int    | *1048576  // 1 MiB
  max_body_bytes:       int    | *10485760 // 10 MiB
  request_id_header:    string | *"X-Request-Id"
  real_ip_header:       string | *"X-Forwarded-For"
  trusted_proxies:      [...string] | *[]
  cors_allowed_origins: [...string] | *[] // retired: read by nothing, warned about when set
  tls: {
    enabled:              bool   | *false
    cert_path:            string | *""
    key_path:             string | *""
    ca_path:              string | *""
    server_name:          string | *""
    insecure_skip_verify: bool   | *false
    // Server-side mTLS termination knob (#25a). Only meaningful on
    // inbound TLS listeners. See internal/tlsconfig ParseClientAuth
    // for the mapping onto tls.ClientAuthType.
    client_auth:          *"" | "none" | "request" | "require" | "permissive" | "strict"
  }
}

datastores: {
  postgres: {
    dsn:               string
    password:          string | *""
    password_secret?:  #SecretRef
    // Optional separate DSN for schema migrations. Production deploys
    // SHOULD set this to a DDL-capable role (`paladin_migrate`) distinct from
    // the runtime role (`paladin_app`) used by `dsn`. Empty → migrations run
    // as the runtime user (fine for dev, unsafe for prod).
    migrate_dsn:               string | *""
    migrate_password:          string | *""
    migrate_password_secret?:  #SecretRef
    // Optional separate DSN for the worker's cross-tenant background DML
    // jobs (purgers, lifecycle reapers, dispatcher outbox). Its user should
    // resolve to a dedicated least-privilege BYPASSRLS role (`paladin_reaper`,
    // `002_roles_and_rls.sql`) — DML-only, no DDL. Empty → fall back to `migrate_dsn`.
    reaper_dsn:               string | *""
    reaper_password:          string | *""
    reaper_password_secret?:  #SecretRef
    pool: {
      max_conns:          int & >= 1 | *20
      min_conns:          int & >= 0 | *2
      max_conn_lifetime:  =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"30m"
      max_conn_idle_time: =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"5m"
    }
    timeouts: {
      // 0s = disabled. Enforce a non-zero value on hot tenants to bound
      // worst-case query time.
      connect:   =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"5s"
      // Server-side statement_timeout. 0 disables (do not ship to prod).
      // Default 30s bounds worst-case query time without breaking the
      // worker loops that occasionally chew through ~1s page-scans.
      statement: =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"30s"
      // How long a role waits at start for Postgres, retrying, before it
      // exits. 0 tries once. Inside the startup probe's window.
      startup_wait: =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"90s"
    }
    healthcheck_period: =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"30s"
    // Optional read replica for listing / counting / searching objects.
    // Off by default; when off no replica pool is opened. Must be a
    // physical standby (or a managed reader endpoint over one). Empty dsn
    // derives the CloudNativePG `<cluster>-ro` service from `dsn`'s
    // `<cluster>-rw` host. Password defaults to the primary's. Reads fall back to the primary while the
    // replica is unreachable or more than max_lag behind ("0s" = no bound).
    replica: {
      enabled:          bool | *false
      dsn:              string | *""
      password:         string | *""
      password_secret?: #SecretRef
      max_lag:          =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"2s"
      lag_check_period: =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"5s"
    }
  }
  // Optional Valkey, where the request rate limits count when
  // middleware.rate_limit.backend is "valkey" (ADR-0046). Nothing else uses it.
  // A single node, a primary, or a proxy in front of a cluster: the client
  // talks to addr alone and does not follow a Valkey Cluster's topology.
  valkey: {
    addr:             string | *""
    username:         string | *""
    password:         string | *""
    password_secret?: #SecretRef
    tls:              bool | *false
    // Bounds dialing and each call. A call past it is decided in the
    // process, at the configured rate per replica.
    timeout: =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"100ms"
  }
}

limits: {
  // Enforced on every upload (internal/uploadpolicy); a bucket's
  // constraints may narrow these, never widen them. max_object_size bounds a
  // single PUT/POST, max_multipart_size an object assembled from parts. Part
  // sizes are IEC units on purpose: S3's minimum part is 5 MiB, and "5MB" is
  // 5 000 000 bytes, below it.
  max_object_size:    =~"^[0-9]+(B|KB|MB|GB|TB|KiB|MiB|GiB|TiB)$" | *"100MB"
  max_multipart_size: =~"^[0-9]+(B|KB|MB|GB|TB|KiB|MiB|GiB|TiB)$" | *"1TB"
  min_part_size:      =~"^[0-9]+(B|KB|MB|GB|KiB|MiB|GiB)$" | *"5MiB"
  max_part_size:      =~"^[0-9]+(B|KB|MB|GB|KiB|MiB|GiB)$" | *"5GiB"
  max_parts:          int & >=1 & <=10000 | *10000
  // Empty → accept anything. A media type's parameters are ignored when
  // matching ("text/plain; charset=utf-8" is text/plain).
  allowed_content_types: [...string] | *[]
  // Presign-URL ttls. Each *_ttl is the lifetime a URL of
  // that kind gets when the caller names none; max_ttl is the most a caller
  // may ask for, at most 168h (the SigV4 ceiling). Config.Validate enforces
  // 0 < *_ttl <= max_ttl <= 168h.
  presign: {
    put_ttl:          =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"15m"
    get_ttl:          =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"15m"
    part_ttl:         =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"15m"
    max_ttl:          =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"168h"
  }
  // Share links (ADR-0053). max_ttl is the longest link, at most 90 days;
  // root_ttl the life of a tenant's share root, at least twice max_ttl.
  // redirect_ttl is how long the presigned GET a redemption answers with
  // lives, raised by size / min_throughput (bytes per second) up to
  // max_redirect_ttl for a large object; session_window how long a download
  // session resumes without a new charge; max_active the live links a tenant
  // may hold unless the tenant's quota sets max_share_links_active;
  // charge_per_download what a redemption charges the tenant budget, the
  // capability's charge_per_request_amount when unset.
  share: {
    max_ttl:          =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"168h"
    root_ttl:         =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"8760h"
    redirect_ttl:     =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"60s"
    max_redirect_ttl: =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"1h"
    session_window:   =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"30m"
    min_throughput:   int & >=1 | *1048576
    max_active:       int & >=1 | *1000
    charge_per_download?: number & >=0
  }
}

// Opt-in features. Off is the shipped state.
features: {
  // share_links serves ShareLinkService and the share host (ADR-0053).
  share_links: bool | *false
}

// share is the share host links are redeemed on: its own origin, routed to
// the api role, never the API's or the console's host. Required when
// features.share_links is on.
share: {
  public_url: string | *""
}

// Auth is the Paladin IAM-plane session issuer + verifier (ADR-0047). The
// role that mints signs ES256 with session_key_path and verifies with its
// public keys; every other role verifies against jwks_url, the JWKS that role
// serves. Three audiences are recognised: paladin-data, paladin-admin,
// paladin-iam.
auth: {
  issuer:                             string | *"paladin"
  session_key_path:                   string | *""
  previous_session_public_key_paths:  [...string] | *[]
  jwks_url:                           string | *""
  jwks_ca_path:                       string | *""
  leeway:               =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"30s"
  access_token_ttl:     =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"15m"
  refresh_token_ttl:    =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"168h"
  scoped_token_max_ttl: =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"24h"
  // OAuth 2.1 Authorization Server (ADR-0009). Disabled by default; tokens
  // reuse the signing_key + *_token_ttl above.
  oauth: {
    enabled:                  bool | *false
    dynamic_registration:     bool | *false
    authorization_code_ttl:   =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"60s"
    allowed_redirect_schemes: [...string] | *["https"]
    consent_url:              string | *""
    token_rate_limit_per_minute:    int | *60
    // The exchange grant's own cap: the MCP server's sessions all count
    // against one client (ADR-0041).
    token_exchange_rate_limit_per_minute: int | *6000
    token_endpoint_allowed_origins: [...string] | *[]
    seed_clients: [...{
      client_id:         string
      redirect_uris:     [...string] | *[]
      allowed_scopes:    [...string] | *[]
      allowed_audiences: [...string] | *[]
      public:            bool | *true
      skip_consent:      bool | *false
      // A confidential client's secret: inline for dev, a Secret otherwise.
      client_secret?:     string
      client_secret_ref?: #SecretRef
      // RFC 8693 token exchange, for the MCP server (ADR-0041).
      token_exchange: bool | *false
    }] | *[]
  }
}

security: {
  // No tenant switches: see types.go.Security.
  // Retired: never read. Accepted so existing configs load; Load warns on true.
  log_sensitive: bool | *false
  // RLS is not configurable — see types.go.Security. The runtime
  // always installs the BeforeAcquire hook because `002_roles_and_rls.sql`
  // makes RLS unavoidable at the DB layer.
}

// Bootstrap groups one-shot startup steps. Each step is opt-in (default
// disabled) and idempotent — restarting the server does not duplicate
// state. See internal/bootstrap/admin.go for the runtime implementation.
bootstrap: {
  // ArgoCD-style platform-admin bootstrap. Reads the password from an
  // environment variable (mounted from a Kubernetes Secret via the chart),
  // creates the dedicated tenant if missing, then either creates the user
  // or — when force_reset=true — rotates its password_hash. Audit entries
  // are written under "iam.bootstrap_admin.create" / ".reset".
  admin: {
    enabled:             bool   | *false
    subject:             string | *"admin"
    tenant_slug:         =~"^[a-z][a-z0-9-]{1,62}[a-z0-9]$" | *"platform"
    tenant_display_name: string | *"Platform"
    display_name:        string | *""
    roles:               [...string] | *["platform.admin"]
    // Either `password` (debug-only, inline) or `password_secret` (k8s
    // Secret coordinates) populates the resolved password. The chart
    // creates the Secret itself — operators don't pre-create it. In-cluster
    // boot resolves password_secret → password and zeroes the ref before
    // any consumer reads cfg.
    password:            string | *""
    password_secret?:    #SecretRef
    // 0 = use the per-mode default (16 in release, 8 in debug/test).
    min_password_length: int & >= 0 | *0
    force_reset:         bool | *false
  }
}

// Middleware bundles cross-cutting interceptor knobs (timeouts, rate
// limiting, resource cache, idempotency).
middleware: {
  timeouts: {
    fast_operation:    =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"5s"
    default_operation: =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"30s"
    s3_operation:      =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"60s"
    long_operation:    =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"2m"
  }
  // Per-tenant request ceiling. Counters live in Postgres, so the limit is
  // shared across replicas rather than granted afresh to each pod.
  //
  // burst / max_tenants / cleanup_* are kept so existing values files keep
  // loading (the loader rejects unknown fields) but are no longer read — they
  // configured the in-memory bucket map that Postgres replaced.
  rate_limit: {
    enabled:             bool   | *true
    requests_per_second: number | *300
    // Where the tenant and token limits count (ADR-0046): "valkey" needs
    // datastores.valkey.addr.
    backend:             "postgres" | "valkey" | *"postgres"
    // How often each replica shares its postgres-backend counts. A tenant
    // can exceed its ceiling by at most (replicas - 1) x rate x this.
    sync_interval:       =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"1s"
    burst:               int    | *500
    max_tenants:         int    | *10000
    cleanup_ttl:         =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"10m"
    cleanup_interval:    =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"5m"
  }
  cache: {
    enabled:  bool | *true
    max_size: int & >= 1 | *1000
    ttl:      =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"5m"
  }
  idempotency: {
    enabled: bool | *true
    ttl:     =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"24h"
  }
}

// Worker role — `serve worker`. Hosts a single ops HTTP listener
// (probes / metrics) and the background-job catalog. The ops port
// defaults to :8090 so the chart's containerPort can match a single
// hard-coded value across the admin and worker roles.
worker: {
  ops: #HTTPServer & {addr: string | *"0.0.0.0:8090"}
  jobs: {
  // Reconciler: closes gaps when S3 events are unavailable / lost.
  reconciler: {
    interval:       =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"30s"
    min_object_age: =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"2h"
    // How long past its URL's expiry a promoted object's upload anchor is
    // settled (ADR-0051), and so how soon a storage migration can move it.
    // It covers a PUT the store accepted just before the URL expired: Paladin
    // does not proxy the bytes, so no timeout of its own bounds that upload.
    // 5m streams limits.max_object_size at its default of 100MB at about
    // 350 KiB/s, with clock skew between Paladin and the store to spare.
    // Raise it with max_object_size, or for slower clients.
    write_settle_grace: =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"5m"
    batch_size:     int & >= 1 | *100
  }
  // Housekeeping: deletes audit_log rows older than audit_log_ttl.
  housekeeping: {
    multipart_ttl:         =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"72h"
    audit_log_ttl:         =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"8760h" // 365d
    operations_ttl:        =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"336h"  // 14d — decided, see docs/ops-housekeeping.md
    event_deliveries_ttl:  =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"336h"  // 14d — see docs/ops-housekeeping.md
    interval:              =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"1h"
  }
  // RefreshTokenReap: drops expired refresh tokens.
  refresh_token_reap: {
    interval: =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"1h"
  }
  // Lifecycle: CEL-based per-bucket expiration. Disable when no buckets
  // carry lifecycle rules to save the per-tick scan.
  lifecycle: {
    enabled:  bool | *true
    interval: =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"30m"
  }
  // Replication: copies each replicated bucket's due objects to its
  // destination bucket, on any backend (ADR-0050).
  replication: {
    enabled:  bool | *false
    interval: =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"5m"
  }
  // Capability: drop expired capability records, with their revocation
  // rows, so both stay bounded. interval=0 disables; expired_for is how
  // long a record stays past its capability's expiry — at least 6m
  // (limes.MinPurgeRetention, checked by Config.Validate).
  // purge_charges also removes the ledger's charges older than
  // charges_older_than — at least 9624h (meter.MinChargeRetention, 401
  // days, checked by Config.Validate). Off by default.
  capability: {
    interval:           =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"1h"
    expired_for:        =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"24h"
    purge_charges:      bool | *false
    charges_older_than: =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"9624h"
  }
  // APIToken: drop expired api_tokens rows. Same shape as Capability
  // — interval=0 disables.
  api_token: {
    interval:    =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"1h"
    expired_for: =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"168h"   // 7 days
  }
  // OAuthClientReap: remove self-registered OAuth clients older than
  // max_age that hold no live grant and no redeemable code. interval=0
  // disables.
  oauth_client_reap: {
    interval: =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"1h"
    max_age:  =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"168h" // 7 days
    // How long an expired authorization code is kept before the same tick
    // deletes it.
    expired_codes_for: =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"24h"
  }
  // Operations runner: dequeues PENDING rows from the operations
  // table and runs the registered Executor. Without it, BatchXxx
  // RPCs enqueue work that nothing ever completes.
  operations: {
    interval: =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"5s"
    // How long a RUNNING operation may go without a heartbeat before it is
    // declared lost and marked FAILED (WORKER_LOST). The runner heartbeats
    // every 30s, so this only catches operations whose worker stopped —
    // between claiming one and writing its result, nothing else in the
    // system would ever look at the row again.
    stale_after: =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"15m"
  }
  // Quota reconciler: recomputes quotas.usage_total_bytes /
  // usage_object_count from live objects and rolls the per-day
  // counters at the UTC day boundary. The upload path only
  // increments those columns and QuotaSoftCheck rejects uploads
  // against them, so without this a tenant that deletes its
  // objects stays counted and eventually cannot write.
  // interval=0 disables — only safe with no quotas configured. The
  // per-day caps reject against these counters, so skipping the roll
  // turns a daily budget into a lifetime one.
  quota_reconcile: {
    interval: =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"15m"
  }
  // Purge drainer: retries byte-reclaim for permanent deletes whose
  // synchronous storage delete failed, and emits paladin.object.purged.
  // The objects row is already gone when the debt is written, so this
  // is the only remaining path to those bytes. interval=0 disables
  // and reinstates the leak.
  purge_drain: {
    interval:    =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"1m"
    max_backoff: =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"1h"
    batch_size:  int & >= 1 | *100
  }
  // Storage migration (ADR-0051). A migration completes once nothing of the
  // tenant is placed in or anchored to its source; the source copies are
  // then kept at least source_copy_retention, for the presigned GET URLs
  // signed for them before their objects moved — those leave no row to wait
  // for. The default is the longest a GET URL can live, max_ttl; a shorter
  // value lets such a URL fail before it expires.
  storage_migration: {
    source_copy_retention: =~"^[0-9]+(ns|us|ms|s|m|h)$" | *limits.presign.max_ttl
  }
  } // close worker.jobs
} // close worker

// Dispatcher role — `serve dispatcher`. The durable webhook fan-out
// loop. Producer (admin pod) writes event_deliveries rows; this pod
// consumes them via FOR UPDATE SKIP LOCKED. Multiple replicas safe.
// Default port 8099 matches the chart's dispatcher containerPort.
dispatcher: {
  ops: #HTTPServer & {addr: string | *"0.0.0.0:8099"}
  // PollInterval — idle-loop sleep when no rows are ready.
  poll_interval:        =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"1s"
  // BatchSize — rows pulled per FOR UPDATE SKIP LOCKED scan.
  batch_size:           int & >= 1 | *50
  // BaseBackoff / MaxBackoff — per-row retry curve, doubles per
  // attempt up to MaxBackoff.
  base_backoff:         =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"5s"
  max_backoff:          =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"1h"
  // DefaultMaxAttempts — retry budget when the sub's
  // HttpSink.MaxAttempts is unset. Beyond this, the row flips to
  // status='failed' and the queue stops touching it.
  default_max_attempts: int & >= 1 | *5
  // ChargeEventsEnabled fans out one paladin.capability.charged event
  // per successful meter.UsageStore.Charge, and one
  // paladin.capability.refunded per refund that returns spend. Default
  // OFF; high cardinality.
  charge_events_enabled: bool | *false
  // AuditMirrorEnabled mirrors every audit_log row to paladin.audit.<action>.
  // Default OFF; even higher cardinality than charges.
  audit_mirror_enabled: bool | *false
  // Sinks switches each kind of sink an event subscription delivers to.
  // Off, the admin API refuses an enabled subscription of the kind, the
  // dispatcher fails its deliveries and dials none of its brokers, and the
  // health page shows the kind off by configuration. On by default.
  sinks: {
    http:     #SinkSwitch
    nats:     #SinkSwitch
    sqs:      #SinkSwitch
    rabbitmq: #SinkSwitch
    kafka:    #SinkSwitch
  }
}

#SinkSwitch: {enabled: bool | *true}

// Storage is the registry of physical object-storage backends. Each
// logical object_key picks one by name; every write path must name a
// backend explicitly — there is no implicit default.
storage: {
  backends: [string]: {
    kind:             "aws-s3" | "s3-compatible" | "gcs" | *"aws-s3"
    provider:         string | *""
    bucket:           string | *""
    region:           string | *""
    endpoint:         string | *""
    public_endpoint:  string | *""
    force_path_style: bool   | *true
    auth: {
      // No default: a backend that names no mode must not fall through to
      // the AWS credential chain (node role, IRSA, env). "" is admitted here
      // only so Config.Validate can refuse it with a message naming the modes.
      mode:                    "" | "static_keys" | "default_chain" | "assume_role" | "web_identity" | *""
      access_key:              string | *""
      access_key_secret?:      #SecretRef
      secret_key:              string | *""
      secret_key_secret?:      #SecretRef
      session_token:           string | *""
      session_token_secret?:   #SecretRef
      role_arn:                string | *""
      session_name:            string | *""
      external_id:             string | *""
      duration_seconds:        int    | *0
      web_identity_token_file: string | *""
    }
    part_size:   =~"^[0-9]+(B|KB|MB|GB)$"     | *"8MB"
    sse: {
      type:   "" | "AES256" | "aws:kms" | *""
      key_id: string | *""
    }
    events: {
      enabled:       bool | *false
      target:        "sqs" | "redis" | "none" | *"none"
      queue_url:     string | *""
      poll_interval: =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"10s"
    }
  }
}

cedar: {
  policy_cache_ttl: =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"30s"
  // ADR-0014 Phase 1: canonical A-shape ObjectKey entity UID. Default false so
  // an env that omits it keeps the legacy UID; the shipped configs set true
  // (behaviourally inert — no policy matches the UID literal).
  canonical_collection_euid: bool | *false
}

// ingest — the storage-event receiver role (`serve ingest`).
//
// This block was missing entirely, and its absence was not neutral. With no
// CUE declaration and nothing in configs/config.yaml, every knob fell back to
// its Go zero value — including dedup_ttl and reaper_interval, which
// serve_ingest passes straight through with no fallback and which
// worker.RunTicker reads as "disabled" when <= 0. So an ingest deployment
// that did not spell both out never reaped `ingested_events` and the table
// grew without bound, while the struct's doc comments promised "Default 24h"
// and "Default 1h" — true of nothing.
//
// The defaults below are those comments, finally made real. Declaring them IS
// a behaviour change for such a deployment: the reaper starts running. That
// is the intended fix, and it is why this landed on its own rather than with
// the drift tests that found it.
ingest: {
  // Gates the whole subsystem; `serve ingest` fails fast when false.
  enabled: bool | *false
  // Which transport adapter starts. Required when enabled.
  driver:  "webhook" | "nats" | "rabbitmq" | "sqs" | *"webhook"

  // DedupTTL — how long ingested_events rows are retained. Must exceed the
  // longest broker re-delivery window expected.
  dedup_ttl:       =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"24h"
  // ReaperInterval — cadence of the reaper that drops rows older than
  // dedup_ttl. Zero would disable it, which is what the gap amounted to.
  reaper_interval: =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"1h"

  // Honoured only when driver=="webhook".
  webhook: {
    addr: string | *"0.0.0.0:8100"
    // HMAC key the source signs the body with. Empty in dev (the publisher
    // signs with "" and the check trivially passes); production sets it,
    // normally through shared_secret_ref.
    shared_secret:      string | *""
    shared_secret_ref?: #SecretRef
    signature_header:   string | *"X-Paladin-Signature"
    max_body_bytes:     int & >= 1 | *1048576
    // Slowloris hardening, mirroring the data plane's HTTP server.
    read_header_timeout: =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"5s"
    read_timeout:        =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"30s"
    write_timeout:       =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"30s"
    idle_timeout:        =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"60s"
  }

  // Honoured only when driver=="nats".
  nats: {
    url:           string | *""
    subject:       string | *""
    queue_group:   string | *""
    jetstream:     bool | *false
    durable_name:  string | *""
    source_format: string | *""
    token:         string | *""
    token_ref?:    #SecretRef
    // Spelled out rather than shared: schema.cue has no #TLS definition, and
    // inventing one here would change how every other block validates.
    tls: {
      enabled:              bool   | *false
      cert_path:            string | *""
      key_path:             string | *""
      ca_path:              string | *""
      server_name:          string | *""
      insecure_skip_verify: bool   | *false
    }
  }

  // Honoured only when driver=="rabbitmq".
  rabbitmq: {
    url:            string | *""
    url_ref?:       #SecretRef
    queue:          string | *""
    prefetch_count: int & >= 0 | *0
    source_format:  string | *""
  }

  // Honoured only when driver=="sqs". The canonical AWS S3 → SQS path.
  sqs: {
    queue_url:          string | *""
    region:             string | *""
    role_arn:           string | *""
    endpoint:           string | *""
    max_messages:       int & >= 1 & <= 10 | *10
    wait_time_seconds:  int & >= 0 & <= 20 | *20
    visibility_timeout: int & >= 0 | *30
    // SNS-wrapped notifications arrive as an envelope around the S3 event.
    unwrap_sns:    bool | *false
    source_format: string | *""
  }
}

mcp: {
  upstreams: #Upstreams
  stdio: {
    enabled: bool | *true
  }
  http: {
    enabled:         bool   | *true
    addr:            string | *":8095"
    session_timeout: =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"10m"
  }
  // OAuth 2.1 Resource-Server posture for the streamable-HTTP MCP server
  // (ADR-0008). Disabled by default — the X-Paladin-Token header path is
  // unchanged. When enabled, set resource_url + authorization_servers so
  // standard MCP clients can discover where to authenticate.
  oauth: {
    enabled:               bool | *false
    resource_url:          string | *""
    authorization_servers: [...string] | *[]
    scopes_supported:      [...string] | *[]
    authorization_server: {
      issuer:                 string | *""
      authorization_endpoint: string | *""
      token_endpoint:         string | *""
      registration_endpoint:  string | *""
    }
    // RFC 8693 exchange for a delegated capability (ADR-0041). Empty client_id: off.
    exchange: {
      client_id:          string | *""
      client_secret:      string | *""
      client_secret_ref?: #SecretRef
      token_url:          string | *""
    }
  }
  // The bridge's DPoP key (PEM PKCS#8, Ed25519 or P-256), for capabilities
  // delegated to it. Inline for dev, dpop_key_secret otherwise.
  dpop_key:         string | *""
  dpop_key_secret?: #SecretRef
}

capability: {
  enabled:                  bool   | *false
  // The platform's ISO 4217 unit for budgets and capabilities that name
  // none. Unstated, it is XXX — no currency — rather than a currency nobody
  // chose; the shipped configs state it.
  currency:                 =~"^[A-Z]{3}$" | *"XXX"
  issuer_name:              string | *""
  trusted_issuers:          [...string] | *[]
  signing_key_path:         string | *""
  signing_key_kid:          string | *""
  // Keys rotated out of signing, still verified and published until the
  // capabilities they signed expire. kid only when signing_key_kid named one.
  previous_public_keys: [...{path: string & !="", kid: string | *""}] | *[]
  default_ttl:              =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"15m"
  // Clock skew allowed on nbf and exp; 0 holds them to the clock exactly.
  verifier_leeway:          =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"30s"
  // Must be positive: there is no verifier without a revocation cache.
  revocation_cache_ttl:     =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"2s"
  // How long a revocation answer is cached while the revocation watcher
  // listens; the TTL above bounds it while the watcher is down.
  revocation_cache_synced_ttl: =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"30s"
  // How long past its TTL a cached answer stands in for a failing
  // revocation store; 0 fails closed.
  revocation_cache_max_stale: =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"30s"
  // Whether CapabilityService.Lease opens budget leases.
  budget_leases: bool | *true
  // DPoP server nonces (RFC 9449 §8). The key is shared by every replica;
  // inline for dev, key_secret otherwise.
  // The DPoP replay cache's share of one key holder; the default is limes'
  // dpop.DefaultReplayEntriesPerHolder (config/defaults_test.go holds them
  // equal).
  dpop_replay: {
    entries_per_holder: int & >0 | *1000
  }
  dpop_nonce: {
    enabled:     bool | *false
    lifetime:    =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"5m"
    key:         string | *""
    key_secret?: #SecretRef
  }
  // Auto-charge knob: amount + unit consumed by the capability
  // interceptor on each billable handler call. The amount is a decimal
  // read exactly, to the nano (nine decimals), in each capability's own
  // unit, which its token pins.
  charge_per_request_amount: number & >=0 | *0
}

// Where the Secrets data names live — a registered backend's credentials, an
// event sink's (ADR-0047). Empty: where the ref names, else the pod's namespace.
runtime_secrets: {
  namespace: string | *""
}

api_token: {
  enabled:          bool | *false
  max_ttl:          =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"8760h"   // 1 year
  verifier_leeway:  =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"30s"
  touch_last_used:  bool | *true
}

#SecretRef: string | {
  name:      string
  key:       string | *"password"
  namespace: string | *""
}

// The planes a role forwards to, and the trust material for the https ones:
// the MCP bridge's and the session role's.
#Upstreams: {
  admin_url: string | *"http://localhost:8090"
  data_url:  string | *"http://localhost:\(#LocalDataPort)"
  iam_url:   string | *"http://localhost:8085"
  // Trust material for whichever URLs above are https://. There is no
  // "enabled" switch on purpose — the URL scheme decides whether a dial is
  // encrypted, so the two cannot disagree. A cluster deployment uses
  // https:// URLs plus ca_path pointing at the mounted internal-mTLS CA
  // bundle; config.MCPUpstreams.Validate rejects https:// without it.
  tls: {
    cert_path:            string | *""
    key_path:             string | *""
    ca_path:              string | *""
    server_name:          string | *""
    insecure_skip_verify: bool   | *false
  }
}

// The console's session role — `serve session` (ADR-0048).
#SessionPort: 8086
session: {
  server: #HTTPServer & {addr: string | *"0.0.0.0:\(#SessionPort)"}
  console_origins: [...=~"^https?://[^/]+$"] | *[]
  upstreams: #Upstreams
  rotate_after: =~"^[0-9]+(ns|us|ms|s|m|h)$" | *"5m"
}

