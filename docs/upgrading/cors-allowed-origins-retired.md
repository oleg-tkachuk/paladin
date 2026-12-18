## Unreleased — cors_allowed_origins is retired

- `cors_allowed_origins` on every listener (`api.server.data`,
  `api.server.iam`, `admin.server`, `session.server`, `worker.ops`,
  `dispatcher.ops`) was read by nothing: no listener ever set a CORS header
  on its account, whatever it named. It is still accepted, so an existing
  config loads, but setting it is a promise the binary does not keep, and
  the load warns once per listener that sets it. Remove it. The shipped
  configs and the chart no longer set it.
- Nothing changes on the wire. A browser on another origin still reaches the
  planes only through the console's session role; the OAuth token endpoint's
  CORS stays `auth.oauth.token_endpoint_allowed_origins`.
