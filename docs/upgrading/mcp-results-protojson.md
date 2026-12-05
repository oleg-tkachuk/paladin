## release/v0.7.0 — MCP tool results are the API's JSON

The MCP bridge wrote a tool's result as `encoding/json` over the generated
Go structs: a oneof under its Go wrapper name (`"Result"`, a
`"BudgetUnreadable"` key), an enum as its number and a
`google.protobuf.Any` as `type_url` plus base64 bytes. Results are now
protojson with the `.proto` field names — oneof arms by their field name,
enums by name, an `Any` unpacked under `@type`, timestamps as RFC 3339
strings, 64-bit integers as strings (`"requeued": "3"`), and a zero
scalar written rather than left out. A script that
read a tool's result by the old keys or numeric values reads the new ones.
