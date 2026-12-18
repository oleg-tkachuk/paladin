## release/v0.8.0 — config keys that nothing read are removed

These keys were declared, defaulted and shipped in every config, and no code
read them. The loader rejects unknown keys, so a config or chart override that
still sets one is refused at load: delete it.

- `middleware.timeouts` (`fast_operation`, `default_operation`,
  `s3_operation`, `long_operation`): no per-RPC deadline was ever applied.
- `middleware.cache` (`enabled`, `max_size`, `ttl`): there is no such cache.
- `middleware.idempotency` (`enabled`, `ttl`): Idempotency-Key replay is always
  on and keeps a response for 24h, whatever this said.
- `middleware.rate_limit.burst`, `max_tenants`, `cleanup_ttl`,
  `cleanup_interval`: they sized the in-memory buckets that the Postgres and
  Valkey backends replaced (ADR-0046).
- `max_body_bytes` and `request_id_header` on every listener
  (`api.server.data`, `api.server.iam`, `admin.server`, `session.server`,
  `worker.ops`, `dispatcher.ops`): no body cap was applied, and the request id
  is always read from `X-Request-Id`. `ingest.webhook.max_body_bytes` is read and stays.
- `cors_allowed_origins` on every listener: no listener ever sent a CORS
  header on its account, whatever it named. The console reaches the planes
  through its session role; the OAuth token endpoint's CORS stays
  `auth.oauth.token_endpoint_allowed_origins`.
- `ingest.nats.tls`: the NATS driver dials with `ingest.nats.url` and the
  token alone. Use a `tls://` URL to connect over TLS.
- `security.log_sensitive`, and with it the `security` block: no secret is ever
  logged. An empty `security:` in a values file is refused too.
