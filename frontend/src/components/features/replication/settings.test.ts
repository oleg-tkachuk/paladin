import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";

import {
  BucketReplicationSchema,
  BucketSchema,
  type Bucket,
} from "@/gen/paladin/admin/v1/types_pb";

import {
  DESTINATION_IS_SELF,
  DESTINATION_NOT_LISTED,
  DESTINATION_SELF,
  ENABLED_NEEDS_DESTINATION,
  REQUEUE_WARNING,
  STOP_WARNING,
  destinationOptions,
  replicationConfirm,
  replicationDirty,
  replicationForm,
  replicationFormError,
  setReplicationRequest,
  type ReplicationForm,
} from "./settings";

const SELF = "storageBackends/primary/buckets/logs";
const DR = "storageBackends/dr/buckets/logs-copy";
const OTHER = "storageBackends/dr/buckets/archive";
const FILTER = 'tags["tier"] == "gold"';

const bucketWith = (replication?: {
  enabled?: boolean;
  destinationBucket?: string;
  filter?: string;
}): Bucket =>
  create(BucketSchema, {
    name: SELF,
    backendId: "primary",
    bucketId: "logs",
    resourceVersion: "7",
    replication: replication && create(BucketReplicationSchema, replication),
  });

const form = (f: Partial<ReplicationForm>): ReplicationForm => ({
  enabled: false,
  destinationBucket: "",
  filter: "",
  ...f,
});

const replicating = bucketWith({
  enabled: true,
  destinationBucket: DR,
  filter: FILTER,
});

describe("replicationForm", () => {
  it.each([
    ["a bucket with no replication set", bucketWith(), form({})],
    [
      "the stored settings",
      replicating,
      form({ enabled: true, destinationBucket: DR, filter: FILTER }),
    ],
  ])("starts from %s", (_, bucket, want) => {
    expect(replicationForm(bucket)).toEqual(want);
  });
});

describe("replicationDirty", () => {
  it.each<[string, ReplicationForm, boolean]>([
    [
      "the stored settings",
      form({ enabled: true, destinationBucket: DR, filter: FILTER }),
      false,
    ],
    [
      "only whitespace around the filter",
      form({ enabled: true, destinationBucket: DR, filter: `  ${FILTER}\n` }),
      false,
    ],
    [
      "replication turned off",
      form({ enabled: false, destinationBucket: DR, filter: FILTER }),
      true,
    ],
    [
      "another destination",
      form({ enabled: true, destinationBucket: OTHER, filter: FILTER }),
      true,
    ],
    [
      "another filter",
      form({ enabled: true, destinationBucket: DR, filter: "size_bytes > 1" }),
      true,
    ],
  ])("is %s → %s", (_, f, want) => {
    expect(replicationDirty(replicating, f)).toBe(want);
  });
});

describe("replicationFormError", () => {
  it.each<[string, ReplicationForm, string | null]>([
    ["off with no destination", form({}), null],
    [
      "on with a destination",
      form({ enabled: true, destinationBucket: DR }),
      null,
    ],
    [
      "on with no destination",
      form({ enabled: true }),
      ENABLED_NEEDS_DESTINATION,
    ],
    [
      "a destination that is the bucket itself",
      form({ enabled: true, destinationBucket: SELF }),
      DESTINATION_IS_SELF,
    ],
    [
      "off, naming the bucket itself",
      form({ destinationBucket: SELF }),
      DESTINATION_IS_SELF,
    ],
  ])("%s → %s", (_, f, want) => {
    expect(replicationFormError(SELF, f)).toBe(want);
  });
});

describe("replicationConfirm", () => {
  const off = bucketWith({ enabled: false, destinationBucket: DR });

  it.each<[string, Bucket, ReplicationForm, string | null]>([
    [
      "enabling",
      off,
      form({ enabled: true, destinationBucket: DR }),
      REQUEUE_WARNING,
    ],
    [
      "a new destination",
      replicating,
      form({ enabled: true, destinationBucket: OTHER, filter: FILTER }),
      REQUEUE_WARNING,
    ],
    [
      "a new filter",
      replicating,
      form({ enabled: true, destinationBucket: DR, filter: "size_bytes > 1" }),
      REQUEUE_WARNING,
    ],
    [
      "turning replication off",
      replicating,
      form({ enabled: false, destinationBucket: DR, filter: FILTER }),
      STOP_WARNING,
    ],
    [
      "a new destination while off",
      off,
      form({ enabled: false, destinationBucket: OTHER }),
      null,
    ],
    [
      "a reformatted filter",
      replicating,
      form({ enabled: true, destinationBucket: DR, filter: ` ${FILTER} ` }),
      null,
    ],
  ])("%s → %s", (_, bucket, f, want) => {
    expect(replicationConfirm(bucket, f)?.warning ?? null).toBe(want);
  });

  it("names the destination the objects are queued for", () => {
    const c = replicationConfirm(
      off,
      form({ enabled: true, destinationBucket: OTHER }),
    );
    expect(c?.title).toBe("Queue every object again?");
    expect(c?.message).toContain(OTHER);
    expect(c?.confirmText).toBe("Save and re-queue");
  });

  it("says turning off stops the copies", () => {
    const c = replicationConfirm(replicating, form({ destinationBucket: DR }));
    expect(c?.title).toBe("Stop replicating?");
    expect(c?.confirmText).toBe("Turn off");
  });
});

describe("setReplicationRequest", () => {
  it("sends the bucket, its version and the trimmed settings", () => {
    expect(
      setReplicationRequest(
        replicating,
        form({
          enabled: true,
          destinationBucket: OTHER,
          filter: `  ${FILTER} `,
        }),
      ),
    ).toEqual({
      name: SELF,
      resourceVersion: "7",
      replication: { enabled: true, destinationBucket: OTHER, filter: FILTER },
    });
  });

  it("keeps the destination and filter when turning off", () => {
    expect(
      setReplicationRequest(
        replicating,
        form({ enabled: false, destinationBucket: DR, filter: FILTER }),
      ).replication,
    ).toEqual({ enabled: false, destinationBucket: DR, filter: FILTER });
  });
});

describe("destinationOptions", () => {
  const listed = [
    create(BucketSchema, {
      name: SELF,
      backendId: "primary",
      bucketId: "logs",
    }),
    create(BucketSchema, {
      name: DR,
      backendId: "dr",
      bucketId: "logs-copy",
      displayName: "Logs copy",
    }),
    create(BucketSchema, { name: OTHER, backendId: "dr", bucketId: "archive" }),
  ];

  it("offers every other registered bucket, by resource name", () => {
    expect(destinationOptions(listed, SELF, "")).toEqual([
      { value: DR, label: "dr/logs-copy — Logs copy" },
      { value: OTHER, label: "dr/archive" },
    ]);
  });

  it("keeps the current destination when the list does not have it", () => {
    const gone = "storageBackends/old/buckets/gone";
    expect(destinationOptions(listed, SELF, gone)).toContainEqual({
      value: gone,
      label: `${gone} ${DESTINATION_NOT_LISTED}`,
    });
  });

  it("marks a stored destination that is the bucket itself", () => {
    expect(destinationOptions(listed, SELF, SELF)).toContainEqual({
      value: SELF,
      label: `${SELF} ${DESTINATION_SELF}`,
    });
  });

  it("adds nothing for a destination the list has", () => {
    expect(destinationOptions(listed, SELF, DR)).toHaveLength(2);
  });
});
