## release/v0.7.0 — `paladin_update_object` advertises only the fields it changes

The MCP tool no longer offers `content_type`, which `UpdateObject` has always
refused, and `update_mask` is now required in its schema, as the RPC already
required it; an empty mask is refused before the call. A client that sent
any of these got an error before and gets one now; nothing that worked
changes.
