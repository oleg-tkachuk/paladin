## release/v0.13.0 — the OAuth sign-in page is rate limited

- Signing in at `/oauth/authorize` counts against the same limits as
  `AuthService.Login`, per subject and per address, and a failed attempt is
  audited as `iam.OAuthLoginFailed`.
- `/oauth/token` limits count per client and address rather than per client.
- `/oauth/register` is limited per address by the new
  `auth.oauth.register_rate_limit_per_minute`, 10 when unset.
- The console server passes the browser's address on, so
  the IAM listener's `trusted_proxies` and `real_ip_header` must cover it;
  otherwise everyone behind the console counts as one address.
