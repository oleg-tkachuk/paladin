import {
  objectClient,
  multipartClient,
  presignClient,
} from "@/lib/connect/client";
import {
  ChecksumAlgorithm,
  type PresignedUrl,
} from "@/gen/paladin/common/v1/resource_pb";
import { PresignTransport } from "@/gen/paladin/data/v1/object_service_pb";
import { KEY_RULE, objectKeyProblem } from "@/lib/objects/objectKey";
import { TransferError, alreadyStored, withRetries } from "./retry";

/**
 * Files at or below this go through the single-shot presigned PUT: one
 * request, no session to abandon if the tab closes. Above it, multipart.
 *
 * 8 MiB is the smallest part S3 semantics allow us to rely on (the 5 MiB
 * floor applies to every part but the last), with headroom. The whole file
 * is hashed in memory before it is presigned, so the threshold also bounds
 * what a single upload holds.
 */
export const MULTIPART_THRESHOLD_BYTES = 8 * 1024 * 1024;

/** Concurrent part PUTs — enough to use the link, few enough that one
 *  failure does not cost several parts at once. */
export const PART_CONCURRENCY = 3;

/** What an object is uploaded as when the browser gives no type. */
export const DEFAULT_CONTENT_TYPE = "application/octet-stream";

/** A key the server would refuse, caught before anything is sent. */
export class ObjectKeyError extends Error {
  constructor(
    readonly key: string,
    readonly reason: string,
  ) {
    super(`The key "${key}" is refused: ${reason}. ${KEY_RULE}`);
    this.name = "ObjectKeyError";
  }
}

/**
 * The key a file is uploaded under: the folder's prefix, then the file's
 * name. A key the server would refuse throws ObjectKeyError, so an upload
 * names its problem before it allocates a row or hashes a byte.
 */
export function uploadKey(
  keyPrefix: string | undefined,
  fileName: string,
): string {
  const key = `${keyPrefix ?? ""}${fileName}`;
  const problem = objectKeyProblem(key);
  if (problem) throw new ObjectKeyError(key, problem);
  return key;
}

/**
 * Headers a browser sets itself and refuses from script: the signature
 * covers them, and the browser's own values are the signed ones — Host is
 * the URL's, Content-Length the body's.
 */
const BROWSER_OWNED_HEADERS = new Set(["host", "content-length"]);

/**
 * The headers a presigned request must carry: every signed header, minus the
 * ones the browser owns. Omitting a signed header makes storage reject the
 * request as a signature mismatch, which reads like a credentials problem.
 */
export function signedRequestHeaders(
  required: Record<string, string> | undefined,
): Record<string, string> {
  const out: Record<string, string> = {};
  for (const [name, value] of Object.entries(required ?? {})) {
    if (!BROWSER_OWNED_HEADERS.has(name.toLowerCase())) out[name] = value;
  }
  return out;
}

/**
 * The SHA-256 of a blob as an upload's checksum_value: base64 of the digest,
 * as S3 writes it. The upload URL is signed for it, so it must be computed
 * over exactly the bytes the URL will be sent.
 */
export async function sha256Base64(blob: Blob): Promise<string> {
  const digest = await crypto.subtle.digest(
    "SHA-256",
    await blob.arrayBuffer(),
  );
  let binary = "";
  for (const byte of new Uint8Array(digest))
    binary += String.fromCharCode(byte);
  return btoa(binary);
}

type Progress = (pct: number) => void;

/** PUTs a body through XHR, for its upload progress; resolves to the ETag. */
function putWithProgress(
  method: string,
  url: string,
  headers: Record<string, string>,
  body: Blob,
  onProgress: Progress,
): Promise<string | undefined> {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    xhr.open(method, url);
    for (const [name, value] of Object.entries(headers)) {
      xhr.setRequestHeader(name, value);
    }
    xhr.upload.onprogress = (e) => {
      if (!e.lengthComputable) return;
      onProgress(Math.round((e.loaded / e.total) * 100));
    };
    xhr.onload = () => {
      if (xhr.status >= 200 && xhr.status < 300) {
        // S3 returns the ETag as a quoted hex string in this header.
        const etag = xhr.getResponseHeader("ETag")?.replace(/"/g, "");
        resolve(etag ?? undefined);
      } else {
        reject(
          new TransferError(
            xhr.status,
            xhr.responseText,
            `PUT failed (${xhr.status}): ${xhr.responseText}`,
          ),
        );
      }
    };
    xhr.onerror = () =>
      reject(new TransferError(0, "", "Network error during upload"));
    xhr.send(body);
  });
}

/**
 * UploadObject → PUT → CompleteObject. The URL is signed for the file's
 * size, Content-Type and SHA-256, so the file is hashed first and the PUT
 * carries every signed header — including If-None-Match: *, which keeps it
 * from replacing an object already at the key.
 *
 * A failed PUT is retried through a URL regenerated for the same object; a
 * retry that meets 412 found the first attempt's bytes stored, and completes.
 *
 * An upload to a key already taken makes a new version (ADR-0054): it is
 * completed under the version UploadObject names, and retried through its
 * first URL, as RegenerateUploadUrl signs only for an object still PENDING.
 */
export async function uploadSingle(args: {
  parent: string;
  file: File;
  tags: Record<string, string>;
  idempotencyKey: string;
  onProgress: Progress;
  /** The folder the object lands in, ending in its delimiter; none is the root. */
  keyPrefix?: string;
  /** Replaces an object at the key in an unversioned bucket (ADR-0054). */
  replaceExisting?: boolean;
}): Promise<string> {
  const { parent, file } = args;
  const key = uploadKey(args.keyPrefix, file.name);
  const checksum = await sha256Base64(file);
  const allocated = await objectClient.uploadObject({
    parent,
    key,
    contentType: file.type || DEFAULT_CONTENT_TYPE,
    sizeHintBytes: BigInt(file.size),
    checksumAlgorithm: ChecksumAlgorithm.SHA256,
    checksumValue: checksum,
    metadata: {},
    tags: args.tags,
    externalRef: "",
    transport: PresignTransport.PUT,
    idempotencyKey: args.idempotencyKey,
    replaceExisting: args.replaceExisting ?? false,
  });
  const url = allocated.uploadUrl;
  if (!url?.url || !allocated.object) {
    throw new Error("UploadObject returned no upload URL");
  }
  const name = allocated.object.name;
  const versionId = allocated.versionId;
  const regenerate = async (): Promise<PresignedUrl> => {
    if (versionId) return url;
    const res = await presignClient.regenerateUploadUrl({ name });
    if (!res.uploadUrl?.url) {
      throw new Error("RegenerateUploadUrl returned no upload URL");
    }
    return res.uploadUrl;
  };
  let etag: string | undefined;
  try {
    etag = await withRetries(url, regenerate, (signed) =>
      putWithProgress(
        signed.method || "PUT",
        signed.url,
        signedRequestHeaders(signed.requiredHeaders),
        file,
        args.onProgress,
      ),
    );
  } catch (e) {
    // CompleteObject reads the stored ETag itself.
    if (!alreadyStored(e)) throw e;
  }
  await objectClient.completeObject({
    name,
    etag: etag ?? "",
    checksumValue: checksum,
    versionId,
  });
  return allocated.object.name;
}

/** One part's PUT; a refusal or a network failure is a TransferError. A
 *  PUT cut off by `signal` is not one: it is not to be retried. */
async function putPart(
  url: PresignedUrl,
  slice: Blob,
  partNumber: number,
  signal: AbortSignal,
): Promise<Response> {
  let res: Response;
  try {
    res = await fetch(url.url, {
      method: url.method || "PUT",
      headers: signedRequestHeaders(url.requiredHeaders),
      body: slice,
      signal,
    });
  } catch (e) {
    if (signal.aborted) throw e;
    throw new TransferError(0, "", `Part ${partNumber} failed: ${String(e)}`);
  }
  if (!res.ok) {
    throw new TransferError(
      res.status,
      await res.text(),
      `Part ${partNumber} failed: ${res.status} ${res.statusText}`,
    );
  }
  return res;
}

/**
 * Runs Initiate → (hash → PresignPart → PUT) × N → Complete and returns the
 * object's resource name.
 *
 * Each part's URL is signed for that part's exact length and SHA-256, and
 * Complete lists every part again with its checksum. Each part's ETag comes
 * back only from its PUT response, and Complete needs all of them; browsers
 * expose that header only when storage lists it in
 * Access-Control-Expose-Headers, which is why a missing one is reported as
 * configuration rather than as a transfer error.
 *
 * A failed part is retried through a freshly presigned URL. A part that
 * still fails stops the others — no new part starts and the PUTs in flight
 * are cut off — and once every worker has stopped the session is aborted: the parts already stored are released
 * rather than left to bill as storage until the reaper notices.
 */
export async function uploadMultipart(args: {
  parent: string;
  file: File;
  tags: Record<string, string>;
  onProgress: Progress;
  /** The folder the object lands in, ending in its delimiter; none is the root. */
  keyPrefix?: string;
  /** Replaces an object at the key in an unversioned bucket (ADR-0054). */
  replaceExisting?: boolean;
}): Promise<string> {
  const { parent, file } = args;
  const init = await multipartClient.initiateMultipartUpload({
    parent,
    key: uploadKey(args.keyPrefix, file.name),
    contentType: file.type || DEFAULT_CONTENT_TYPE,
    sizeBytes: BigInt(file.size),
    tags: args.tags,
    checksumAlgorithm: ChecksumAlgorithm.SHA256,
    replaceExisting: args.replaceExisting ?? false,
  });
  const objectName = init.object?.name ?? "";
  if (!objectName || !init.uploadId) {
    throw new Error("InitiateMultipartUpload returned no session");
  }

  // The server picks the part size and count; the part URLs are signed for
  // exactly those lengths, so the slices must match them.
  const partSize = Number(init.recommendedPartSize);
  const partsTotal =
    init.totalParts || Math.max(1, Math.ceil(file.size / partSize));
  const done = new Array<{ etag: string; checksum: string }>(partsTotal);

  // Set by the first part that fails for good: the other workers stop, so
  // nothing reaches storage after the session is aborted.
  const stop = new AbortController();
  let failure: unknown;

  try {
    let bytesSent = 0;
    let next = 0;
    const worker = async () => {
      for (;;) {
        if (stop.signal.aborted) return;
        const index = next++;
        if (index >= partsTotal) return;
        const partNumber = index + 1; // S3 part numbers are 1-based
        const start = index * partSize;
        const slice = file.slice(start, Math.min(start + partSize, file.size));
        const checksum = await sha256Base64(slice);
        if (stop.signal.aborted) return;

        const presign = async (): Promise<PresignedUrl> => {
          stop.signal.throwIfAborted();
          const signed = await multipartClient.presignPart({
            objectName,
            uploadId: init.uploadId,
            partNumber,
            checksumValue: checksum,
          });
          if (!signed.uploadUrl?.url) {
            throw new Error(`No presigned URL for part ${partNumber}`);
          }
          return signed.uploadUrl;
        };
        const res = await withRetries(undefined, presign, (url) =>
          putPart(url, slice, partNumber, stop.signal),
        );
        const etag = (res.headers.get("ETag") ?? "").replaceAll('"', "");
        if (!etag) {
          throw new Error(
            `Part ${partNumber} returned no ETag — the storage backend must ` +
              `list it in Access-Control-Expose-Headers for browser uploads`,
          );
        }
        done[index] = { etag, checksum };
        bytesSent += slice.size;
        args.onProgress(Math.round((bytesSent / file.size) * 100));
      }
    };
    await Promise.all(
      Array.from({ length: Math.min(PART_CONCURRENCY, partsTotal) }, () =>
        worker().catch((e: unknown) => {
          if (stop.signal.aborted) return;
          failure = e;
          stop.abort();
        }),
      ),
    );
    if (stop.signal.aborted) throw failure;

    await multipartClient.completeMultipartUpload({
      objectName,
      uploadId: init.uploadId,
      parts: done.map((p, i) => ({
        partNumber: i + 1,
        etag: p.etag,
        checksumValue: p.checksum,
      })),
    });
    return objectName;
  } catch (e) {
    // Best-effort: a failed abort must not mask the error that caused it.
    try {
      await multipartClient.abortMultipartUpload({
        objectName,
        uploadId: init.uploadId,
      });
    } catch {
      /* the reaper sweeps abandoned sessions */
    }
    throw e;
  }
}
