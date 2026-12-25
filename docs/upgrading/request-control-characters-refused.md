## release/v0.10.0, sdk/python/v0.169.0, sdk/go/v0.169.0 — request text holding a control character is refused on every RPC

- Every RPC on the data, admin and IAM planes refuses a request whose
  strings hold a control character — Unicode category Cc: U+0000–U+001F,
  U+007F and U+0080–U+009F — as `INVALID_ARGUMENT`, before any handler runs.
  Tab, line feed and carriage return pass. Until now only NUL (U+0000) was
  refused this way.
- The message names the field and never its value: `key: holds a control
  character`, `metadata.value: holds a control character`. A request holding
  NUL is answered with this text too, in place of `holds a NUL character`; a
  client that matches on the old text has to change.
- Such text was stored and came back as it was sent, so an escape sequence in
  an object's metadata or in a call the audit log records ran on the terminal
  of whoever printed it.
- Every string counts, as before: singular and repeated fields, map keys and
  values, nested messages and well-known types. `bytes` fields are not
  checked. Format characters, such as the joiner inside an emoji, pass.
- What is already stored is not changed and stays readable. Writing it back
  is refused: an update that sends such metadata, tags or a display name
  again has to clean it first. So is naming it in a request: an object stored
  before release/v0.5.0 under a key holding such a character is reached by
  its resource name, not looked up by its key.
- A password holding such a character no longer signs in; an administrator
  resets it with `ResetPassword`.
- Both SDKs' fakes (`paladintest`, `paladin.testing`) refuse the same
  requests with the same text.
