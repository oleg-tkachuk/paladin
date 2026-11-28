import { beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";

import { render, screen } from "@/test/utils";
import { ListFailedReplicasResponseSchema } from "@/gen/paladin/admin/v1/bucket_service_pb";
import type { Bucket } from "@/gen/paladin/admin/v1/types_pb";

const h = vi.hoisted(() => ({ list: vi.fn() }));
vi.mock("@/lib/connect/client", () => ({
  bucketClient: { listFailedReplicas: h.list, redriveReplicas: vi.fn() },
}));
vi.mock("@/components/ui/Notification", () => ({
  useNotification: () => ({ showNotification: vi.fn() }),
}));

let bucket: Bucket;
vi.mock("../bucket-context", () => ({
  useBucket: () => ({
    bucket,
    setBucket: vi.fn(),
    refetch: vi.fn(),
    owner: null,
    changesBlocked: null,
  }),
}));

import BucketReplicationPage from "./page";

const NAME = "storageBackends/primary/buckets/logs";

const withReplication = (replication?: Partial<Bucket["replication"]>) =>
  ({
    $typeName: "paladin.admin.v1.Bucket",
    name: NAME,
    resourceVersion: "3",
    replication: replication && {
      $typeName: "paladin.admin.v1.BucketReplication",
      enabled: false,
      destinationBucket: "",
      filter: "",
      ...replication,
    },
  }) as unknown as Bucket;

describe("BucketReplicationPage", () => {
  beforeEach(() => {
    h.list.mockReset();
    h.list.mockResolvedValue(create(ListFailedReplicasResponseSchema, {}));
  });

  it("shows where the bucket replicates to, and which objects", async () => {
    bucket = withReplication({
      enabled: true,
      destinationBucket: "storageBackends/dr/buckets/logs-copy",
      filter: 'tags["tier"] == "gold"',
    });
    render(<BucketReplicationPage />);
    expect(screen.getByText("On")).toBeInTheDocument();
    expect(
      screen.getByText("storageBackends/dr/buckets/logs-copy"),
    ).toBeInTheDocument();
    expect(screen.getByText('tags["tier"] == "gold"')).toBeInTheDocument();
    // The failed replicas are this bucket's.
    expect(
      await screen.findByText(/no failed replicas/i, { exact: false }),
    ).toBeInTheDocument();
    expect(h.list.mock.calls[0][0].name).toBe(NAME);
  });

  it("says replication is off, and still lists what failed before", async () => {
    bucket = withReplication();
    render(<BucketReplicationPage />);
    expect(screen.getByText("Off")).toBeInTheDocument();
    expect(screen.getByText("every object")).toBeInTheDocument();
    expect(
      await screen.findByText(/no failed replicas/i, { exact: false }),
    ).toBeInTheDocument();
  });

  it("no longer claims the API is not wired", () => {
    bucket = withReplication();
    render(<BucketReplicationPage />);
    expect(screen.queryByText(/under refactor/i)).not.toBeInTheDocument();
  });
});
