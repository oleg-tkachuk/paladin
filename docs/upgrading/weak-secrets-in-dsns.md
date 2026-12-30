## release/v0.13.0 — more published credentials stop a deployment from starting

- Outside the disposable environments, the server also refuses to start when a
  Postgres DSN, `ingest.rabbitmq.url`, `ingest.nats.token`,
  `capability.dpop_nonce.key`, an OAuth seed client or the MCP exchange client
  carries a password this repository publishes, or a placeholder. Set a real
  secret in each field the error names.
