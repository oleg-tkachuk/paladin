## release/v0.12.0, sdk/python/v0.173.0, sdk/go/v0.173.0 — the Python SDK requires Python 3.14

- **Breaking, Python SDK.** `requires-python` is `>=3.14`; 3.13 is no longer
  installable or tested. A worker on 3.13 stays on the last SDK release that
  supported it, or moves to 3.14 or 3.15.
