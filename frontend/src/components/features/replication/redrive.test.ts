import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";

import { ReplicaLocationSchema } from "@/gen/paladin/admin/v1/bucket_service_pb";

import {
  NOT_REPLICATING,
  redriveBlocked,
  redriveRequest,
  redrivenNotice,
  replicaPath,
} from "./redrive";

const BUCKET = "storageBackends/primary/buckets/logs";
const location = create(ReplicaLocationSchema, {
  tenantId: "7d1e2f3a-0b4c-4d5e-8f60-718293a4b5c6",
  collection: "docs",
  key: "2026/11/a.json",
});

describe("redriveRequest", () => {
  it("names every failed replica of the bucket", () => {
    expect(redriveRequest(BUCKET, { kind: "all" })).toEqual({
      name: BUCKET,
      target: { case: "allFailed", value: true },
    });
  });

  it("names one replica by its location", () => {
    expect(redriveRequest(BUCKET, { kind: "one", location })).toEqual({
      name: BUCKET,
      target: { case: "replica", value: location },
    });
  });
});

describe("replicaPath", () => {
  it("reads collection, then key", () => {
    expect(replicaPath(location)).toBe("docs/2026/11/a.json");
  });

  it("is empty for no location", () => {
    expect(replicaPath(undefined)).toBe("");
  });
});

describe("redrivenNotice", () => {
  it("says nothing was redriven when none was failed", () => {
    const n = redrivenNotice(0n);
    expect(n.type).toBe("info");
    expect(n.title).toBe("Nothing to redrive");
  });

  it("counts one replica in the singular", () => {
    const n = redrivenNotice(1n);
    expect(n.type).toBe("success");
    expect(n.message).toMatch(/^1 failed replica due now/);
  });

  it("counts several in the plural", () => {
    expect(redrivenNotice(1200n).message).toMatch(/failed replicas due now/);
  });
});

describe("redriveBlocked", () => {
  type Subject = Parameters<typeof redriveBlocked>[0];
  const replicating = {
    replication: {
      enabled: true,
      destinationBucket: "storageBackends/dr/buckets/copy",
    },
  } as Subject;

  it("allows a redrive of a bucket that replicates", () => {
    expect(redriveBlocked(replicating, null)).toBeNull();
  });

  it("says a blocked change first", () => {
    expect(redriveBlocked(replicating, "The owner is in the trash.")).toBe(
      "The owner is in the trash.",
    );
  });

  it("refuses a bucket with replication off, or no destination", () => {
    for (const replication of [
      undefined,
      { enabled: false, destinationBucket: "storageBackends/dr/buckets/copy" },
      { enabled: true, destinationBucket: "" },
    ]) {
      expect(redriveBlocked({ replication } as Subject, null)).toBe(
        NOT_REPLICATING,
      );
    }
  });
});
