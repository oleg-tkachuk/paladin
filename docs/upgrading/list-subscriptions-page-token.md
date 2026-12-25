## release/v0.10.0 — ListSubscriptions refuses a malformed page_token

`ListSubscriptions` on the admin plane answers `INVALID_ARGUMENT` when
`page_token` is set and is not one the list returned as `next_page_token`. It
used to drop such a token and answer the first page again.
