## release/v0.14.0, sdk/python/v0.176.0, sdk/go/v0.176.0 — capabilities are listed by the start of their subject

- `ListCapabilitiesRequest` takes `subject_prefix`: the capabilities issued to
  a subject that starts with it. Naming both it and `subject` is
  `InvalidArgument`.
