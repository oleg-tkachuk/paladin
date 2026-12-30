// The storage.backends entry that declares a registered backend to the
// server. The server's planes build storage clients from that list alone, so
// a backend it leaves out can be probed but cannot hold a bucket.
import {
  StorageKind,
  type StorageBackend,
} from "@/gen/paladin/admin/v1/types_pb";

/** What a backend the server's configuration leaves out is marked with. */
export const UNDECLARED_LABEL = "Not in server config";
export const UNDECLARED_HINT =
  "No bucket can be created on it until the server's storage.backends lists it.";

/** The kinds as the configuration spells them. */
const CONFIG_KIND: Partial<Record<StorageKind, string>> = {
  [StorageKind.AWS_S3]: "aws-s3",
  [StorageKind.S3_COMPATIBLE]: "s3-compatible",
  [StorageKind.GCS]: "gcs",
};

/** The keys a credentials Secret holds, which the connectivity probe reads. */
export const ACCESS_KEY_FIELD = "access_key_id";
export const SECRET_KEY_FIELD = "secret_access_key";

/** Stands for a Secret the backend's reference does not name. */
const SECRET_PLACEHOLDER = "<secret-name>";

/** "name" or "namespace/name", as the server reads a credentials reference. */
function secretOf(ref: string): { name: string; namespace?: string } {
  const trimmed = ref.trim();
  if (!trimmed || trimmed.includes("://")) return { name: SECRET_PLACEHOLDER };
  const slash = trimmed.indexOf("/");
  if (slash < 0) return { name: trimmed };
  return {
    namespace: trimmed.slice(0, slash),
    name: trimmed.slice(slash + 1) || SECRET_PLACEHOLDER,
  };
}

/** A JSON string is a YAML one, whatever characters it holds. */
const quoted = (value: string) => JSON.stringify(value);

function secretRef(ref: string, key: string): string {
  const { name, namespace } = secretOf(ref);
  const fields = [`name: ${quoted(name)}`, `key: ${key}`];
  if (namespace) fields.push(`namespace: ${quoted(namespace)}`);
  return `{ ${fields.join(", ")} }`;
}

type Declared = Pick<
  StorageBackend,
  | "backendId"
  | "kind"
  | "region"
  | "endpoint"
  | "publicEndpoint"
  | "forcePathStyle"
  | "credentialsSecretRef"
>;

/** The entry to add, as YAML. It names the Secret and never holds a key. */
export function configEntry(b: Declared): string {
  const kind = CONFIG_KIND[b.kind];
  return [
    "storage:",
    "  backends:",
    `    ${quoted(b.backendId)}:`,
    kind && `      kind: ${kind}`,
    b.region && `      region: ${quoted(b.region)}`,
    `      endpoint: ${quoted(b.endpoint)}`,
    b.publicEndpoint && `      public_endpoint: ${quoted(b.publicEndpoint)}`,
    `      force_path_style: ${b.forcePathStyle}`,
    "      auth:",
    "        mode: static_keys",
    `        access_key_secret: ${secretRef(b.credentialsSecretRef, ACCESS_KEY_FIELD)}`,
    `        secret_key_secret: ${secretRef(b.credentialsSecretRef, SECRET_KEY_FIELD)}`,
  ]
    .filter(Boolean)
    .join("\n");
}
