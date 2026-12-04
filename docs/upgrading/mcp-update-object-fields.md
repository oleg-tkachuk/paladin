## Unreleased — `paladin_update_object` advertises only the fields it changes

The MCP tool no longer offers `content_type`, which `UpdateObject` has always
refused, and `update_mask` is now required in its schema, as the RPC already
required it. A client that sent either form got an error before and gets one
from the schema now; nothing that worked changes.
