import { load } from "js-yaml";
import { describe, expect, it } from "vitest";

import { StorageKind } from "@/gen/paladin/admin/v1/types_pb";

import { configEntry } from "./configEntry";

const BACKEND = {
  backendId: "minio-dev",
  kind: StorageKind.S3_COMPATIBLE,
  region: "us-east-1",
  endpoint: "http://minio:9000",
  publicEndpoint: "https://s3.example.com",
  forcePathStyle: true,
  credentialsSecretRef: "storage/minio-keys",
};

describe("configEntry", () => {
  it("writes the entry the server reads, its keys by Secret", () => {
    expect(configEntry(BACKEND)).toBe(
      `storage:
  backends:
    "minio-dev":
      kind: s3-compatible
      region: "us-east-1"
      endpoint: "http://minio:9000"
      public_endpoint: "https://s3.example.com"
      force_path_style: true
      auth:
        mode: static_keys
        access_key_secret: { name: "minio-keys", key: access_key_id, namespace: "storage" }
        secret_key_secret: { name: "minio-keys", key: secret_access_key, namespace: "storage" }`,
    );
  });

  // An id is free text on the server, and this is pasted into its config.
  it("keeps an id that holds YAML syntax one key", () => {
    const backendId = "a: b\n  c";
    const entry = load(configEntry({ ...BACKEND, backendId })) as {
      storage: { backends: Record<string, { endpoint: string }> };
    };
    expect(Object.keys(entry)).toEqual(["storage"]);
    expect(Object.keys(entry.storage)).toEqual(["backends"]);
    expect(Object.keys(entry.storage.backends)).toEqual([backendId]);
    expect(entry.storage.backends[backendId].endpoint).toBe(BACKEND.endpoint);
  });

  it("leaves out what the backend does not set", () => {
    const entry = configEntry({
      ...BACKEND,
      kind: StorageKind.AWS_S3,
      region: "",
      publicEndpoint: "",
      forcePathStyle: false,
    });
    expect(entry).toContain("kind: aws-s3");
    expect(entry).toContain("force_path_style: false");
    expect(entry).not.toMatch(/region|public_endpoint/);
  });

  it.each([
    ["minio-keys", '{ name: "minio-keys", key: access_key_id }'],
    ["vault://kv/minio", '{ name: "<secret-name>", key: access_key_id }'],
    ["", '{ name: "<secret-name>", key: access_key_id }'],
  ])("reads the reference %o", (credentialsSecretRef, secret) => {
    expect(configEntry({ ...BACKEND, credentialsSecretRef })).toContain(
      `access_key_secret: ${secret}`,
    );
  });
});
