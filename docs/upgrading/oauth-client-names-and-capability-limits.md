## release/v0.14.0, sdk/python/v0.176.0, sdk/go/v0.176.0 — connected applications are named, and capabilities say what limits them

- `OAuthGrant` and `UserCapability` answer `client_name`, what the client calls
  itself. A client that registered itself chose the name, so show `client_id`
  beside it.
- `UserCapability` answers the resources a capability is narrowed to, and its
  `request_ceiling` and `budget_ceiling`. A server older than this leaves both
  ceilings unset, which says nothing of what limits the capability.
