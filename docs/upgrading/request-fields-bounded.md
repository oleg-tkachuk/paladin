## release/v0.10.0, sdk/python/v0.170.0, sdk/go/v0.170.0 — every text, list and map of a request has a largest size

- Every string, list and map a caller fills in a request declares its largest
  size in the contract. A larger one is refused as `INVALID_ARGUMENT` before
  any handler runs, with protovalidate's message and the
  `buf.validate.Violations` detail naming the field and the rule. Until now
  most were held only by the 4 MiB a whole request may take.
- The limits, in characters unless said otherwise:

  | Field | Limit |
  |---|---|
  | Resource names and parents | 1024; `resource_name` of the policy RPCs 2048 |
  | Ids and `resource_version` | 255 |
  | Object keys | 1024 bytes; a new key keeps its own limit of 731 |
  | Display names, content types, roles, scopes, audiences, regions and other short text | 255 |
  | Subjects, reasons, passwords, checksums, ETags, `external_ref`, `idempotency_key`, `cache_control`, `content_disposition` | 1024 |
  | URLs, endpoints, secret references, OAuth client ids, a capability's resource prefixes and URIs | 2048 |
  | Page tokens, Kafka `brokers` | 8192 |
  | CEL filters and expressions, a lifecycle rule's `match` | 16 KiB |
  | Bearer tokens, certificates and keys | 65536 |
  | Cedar policies | 256 KiB |
  | Metadata, tags and labels | 256 entries, 255 per key, 4096 per value |
  | Lists | 100 entries; 256 tag keys to delete, 1000 lifecycle rules, 1000 collections, 10000 multipart parts |

- A limit the contract already declared is unchanged.
- What is already stored is not changed and stays readable. An update that
  sends a larger value back is refused, whether or not its update mask names
  the field: leave the field out, or shorten it.
- Both SDKs' fakes (`paladintest`, `paladin.testing`) refuse the same
  requests, since they validate against the same contract.
