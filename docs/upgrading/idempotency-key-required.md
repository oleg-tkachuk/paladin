## release/v0.9.0 — more RPCs require an `Idempotency-Key`

- **Ten more RPCs answer `InvalidArgument` without an `Idempotency-Key`**, as
  `Create*` and `Issue*` already did, because repeating one silently did its
  work twice: `CapabilityService.Delegate` and `Lease`,
  `BackendService.RotateCredentials`, `ObjectService.UploadObject` and
  `CopyObject`, `MultipartUploadService.InitiateMultipartUpload`, and
  `BatchService.BatchDeleteObjects`, `BatchCopyObjects`, `BatchRestoreObjects`
  and `BatchUpdateTags`.
- The console and both SDKs already send a key on every one of these. A
  client that calls the API itself has to add the header; `UploadObject` and
  `InitiateMultipartUpload` also accept the request's `idempotency_key` field.
- An SDK call made under `WithoutIdempotencyKey` / `no_idempotency_key` to one
  of them is now refused.
