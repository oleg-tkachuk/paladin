## release/v0.7.0 — a path that is not a procedure is a 404 on every plane

A request to a path no procedure could have — `GET /`, a probe, a browser —
was answered `501 Not Implemented` and logged at error. It is now a plain
`404`. A call to a procedure the release does not serve is still
`unimplemented` (HTTP 501), and is logged at warn rather than error.
