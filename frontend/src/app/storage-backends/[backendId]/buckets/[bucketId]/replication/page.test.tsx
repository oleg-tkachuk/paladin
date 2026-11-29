import { createContext, useContext, useState } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import userEvent from "@testing-library/user-event";

import { fireEvent, render, screen, waitFor } from "@/test/utils";
import {
  ListBucketsResponseSchema,
  ListFailedReplicasResponseSchema,
} from "@/gen/paladin/admin/v1/bucket_service_pb";
import {
  BucketReplicationSchema,
  BucketSchema,
  type Bucket,
} from "@/gen/paladin/admin/v1/types_pb";
import type { CELState } from "@/hooks/useCELValidation";
import {
  ENABLED_NEEDS_DESTINATION,
  REQUEUE_WARNING,
  STOP_WARNING,
} from "@/components/features/replication/settings";

const h = vi.hoisted(() => ({
  list: vi.fn(),
  listBuckets: vi.fn(),
  setReplication: vi.fn(),
  notify: vi.fn(),
  cel: { status: "valid" } as CELState,
}));
vi.mock("@/lib/connect/client", () => ({
  bucketClient: {
    listFailedReplicas: h.list,
    redriveReplicas: vi.fn(),
    listBuckets: h.listBuckets,
    setReplication: h.setReplication,
  },
}));
vi.mock("@/components/ui/Notification", () => ({
  useNotification: () => ({ showNotification: h.notify }),
}));
vi.mock("@/hooks/useCELValidation", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/useCELValidation")>()),
  useCELValidation: () => h.cel,
}));

interface BucketCtx {
  bucket: Bucket;
  setBucket: (b: Bucket) => void;
  changesBlocked: string | null;
}
const TestBucket = createContext<BucketCtx | null>(null);
vi.mock("../bucket-context", () => ({
  useBucket: () => ({
    ...useContext(TestBucket)!,
    refetch: vi.fn(),
    owner: null,
  }),
}));

import BucketReplicationPage from "./page";

const NAME = "storageBackends/primary/buckets/logs";
const DR = "storageBackends/dr/buckets/logs-copy";
const ARCHIVE = "storageBackends/dr/buckets/archive";
const FILTER = 'tags["tier"] == "gold"';

const withReplication = (replication?: {
  enabled?: boolean;
  destinationBucket?: string;
  filter?: string;
}) =>
  create(BucketSchema, {
    name: NAME,
    backendId: "primary",
    bucketId: "logs",
    resourceVersion: "3",
    replication: replication && create(BucketReplicationSchema, replication),
  });

const registered = [
  create(BucketSchema, { name: NAME, backendId: "primary", bucketId: "logs" }),
  create(BucketSchema, { name: DR, backendId: "dr", bucketId: "logs-copy" }),
  create(BucketSchema, { name: ARCHIVE, backendId: "dr", bucketId: "archive" }),
];

function renderPage(bucket: Bucket, changesBlocked: string | null = null) {
  function Harness() {
    const [b, setBucket] = useState(bucket);
    return (
      <TestBucket.Provider value={{ bucket: b, setBucket, changesBlocked }}>
        <BucketReplicationPage />
      </TestBucket.Provider>
    );
  }
  return render(<Harness />);
}

const saveButton = () => screen.getByRole("button", { name: "Save" });

async function pickDestination(
  user: ReturnType<typeof userEvent.setup>,
  label: RegExp,
) {
  await user.click(screen.getByLabelText("Destination"));
  await user.click(await screen.findByRole("option", { name: label }));
}

describe("BucketReplicationPage", () => {
  beforeEach(() => {
    h.list.mockReset();
    h.list.mockResolvedValue(create(ListFailedReplicasResponseSchema, {}));
    h.listBuckets.mockReset();
    h.listBuckets.mockResolvedValue(
      create(ListBucketsResponseSchema, { buckets: registered }),
    );
    h.setReplication.mockReset();
    h.setReplication.mockImplementation(
      async (req: { replication: Bucket["replication"] }) =>
        create(BucketSchema, {
          ...withReplication(req.replication ?? undefined),
          resourceVersion: "4",
        }),
    );
    h.notify.mockReset();
    h.cel = { status: "valid" };
  });

  it("shows where the bucket replicates to, and which objects", async () => {
    renderPage(
      withReplication({ enabled: true, destinationBucket: DR, filter: FILTER }),
    );
    expect(screen.getByText("On")).toBeInTheDocument();
    expect(screen.getByRole("switch", { name: "Replicate" })).toBeChecked();
    expect(screen.getByLabelText("Destination")).toHaveTextContent(DR);
    expect(screen.getByLabelText("Filter (CEL)")).toHaveValue(FILTER);
    // The failed replicas are this bucket's.
    expect(
      await screen.findByText(/no failed replicas/i, { exact: false }),
    ).toBeInTheDocument();
    expect(h.list.mock.calls[0][0].name).toBe(NAME);
    expect(saveButton()).toBeDisabled();
  });

  it("says replication is off, and still lists what failed before", async () => {
    renderPage(withReplication());
    expect(screen.getByText("Off")).toBeInTheDocument();
    expect(screen.getByRole("switch", { name: "Replicate" })).not.toBeChecked();
    expect(screen.getByText(/every object/)).toBeInTheDocument();
    expect(
      await screen.findByText(/no failed replicas/i, { exact: false }),
    ).toBeInTheDocument();
  });

  it("offers the other registered buckets, not the bucket itself", async () => {
    const user = userEvent.setup();
    renderPage(withReplication());
    await user.click(screen.getByLabelText("Destination"));
    expect(
      await screen.findByRole("option", { name: /dr\/logs-copy/ }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("option", { name: /dr\/archive/ }),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("option", { name: /primary\/logs/ }),
    ).not.toBeInTheDocument();
  });

  it("will not turn replication on with no destination", async () => {
    const user = userEvent.setup();
    renderPage(withReplication());
    await user.click(screen.getByRole("switch", { name: "Replicate" }));
    expect(screen.getByText(ENABLED_NEEDS_DESTINATION)).toBeInTheDocument();
    expect(saveButton()).toBeDisabled();
  });

  it("enables replication after confirming the re-queue, and redrive follows", async () => {
    const user = userEvent.setup();
    h.list.mockResolvedValue(
      create(ListFailedReplicasResponseSchema, {
        replicas: [
          {
            location: { tenantId: "t", collection: "docs", key: "a.json" },
            attempts: 2,
          },
        ],
      }),
    );
    renderPage(withReplication());
    expect(
      await screen.findByRole("button", { name: "Redrive docs/a.json" }),
    ).toBeDisabled();

    await user.click(screen.getByRole("switch", { name: "Replicate" }));
    await pickDestination(user, /dr\/logs-copy/);
    await user.click(saveButton());

    expect(await screen.findByText(REQUEUE_WARNING)).toBeInTheDocument();
    expect(h.setReplication).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Save and re-queue" }));

    await waitFor(() => expect(h.setReplication).toHaveBeenCalledTimes(1));
    expect(h.setReplication.mock.calls[0][0]).toEqual({
      name: NAME,
      resourceVersion: "3",
      replication: { enabled: true, destinationBucket: DR, filter: "" },
    });
    expect(h.notify).toHaveBeenCalledWith(
      expect.objectContaining({ type: "success" }),
    );
    // The saved bucket replicates, so its failed replicas can be redriven.
    await waitFor(() =>
      expect(
        screen.getByRole("button", { name: "Redrive docs/a.json" }),
      ).toBeEnabled(),
    );
    expect(screen.getByText("On")).toBeInTheDocument();
    expect(saveButton()).toBeDisabled();
  });

  it("confirms a new filter of a replicating bucket", async () => {
    const user = userEvent.setup();
    renderPage(withReplication({ enabled: true, destinationBucket: DR }));
    fireEvent.change(screen.getByLabelText("Filter (CEL)"), {
      target: { value: "  size_bytes > 1 " },
    });
    await user.click(saveButton());
    await user.click(
      await screen.findByRole("button", { name: "Save and re-queue" }),
    );
    await waitFor(() => expect(h.setReplication).toHaveBeenCalledTimes(1));
    expect(h.setReplication.mock.calls[0][0].replication).toEqual({
      enabled: true,
      destinationBucket: DR,
      filter: "size_bytes > 1",
    });
  });

  it("confirms a new destination of a replicating bucket", async () => {
    const user = userEvent.setup();
    renderPage(withReplication({ enabled: true, destinationBucket: DR }));
    await pickDestination(user, /dr\/archive/);
    await user.click(saveButton());
    expect(await screen.findByText(REQUEUE_WARNING)).toBeInTheDocument();
  });

  it("warns that turning off stops the copies and the redrives", async () => {
    const user = userEvent.setup();
    renderPage(withReplication({ enabled: true, destinationBucket: DR }));
    await user.click(screen.getByRole("switch", { name: "Replicate" }));
    await user.click(saveButton());
    expect(await screen.findByText(STOP_WARNING)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Turn off" }));
    await waitFor(() => expect(h.setReplication).toHaveBeenCalledTimes(1));
    expect(h.setReplication.mock.calls[0][0].replication).toEqual({
      enabled: false,
      destinationBucket: DR,
      filter: "",
    });
  });

  it("saves a change to a bucket that does not replicate without asking", async () => {
    const user = userEvent.setup();
    renderPage(withReplication());
    fireEvent.change(screen.getByLabelText("Filter (CEL)"), {
      target: { value: FILTER },
    });
    await user.click(saveButton());
    await waitFor(() => expect(h.setReplication).toHaveBeenCalledTimes(1));
    expect(screen.queryByText(REQUEUE_WARNING)).not.toBeInTheDocument();
  });

  it("says why a save failed", async () => {
    const user = userEvent.setup();
    h.setReplication.mockRejectedValue(new Error("version conflict"));
    renderPage(withReplication());
    fireEvent.change(screen.getByLabelText("Filter (CEL)"), {
      target: { value: FILTER },
    });
    await user.click(saveButton());
    await waitFor(() =>
      expect(h.notify).toHaveBeenCalledWith(
        expect.objectContaining({ type: "error", message: "version conflict" }),
      ),
    );
  });

  it.each<[string, CELState]>([
    ["invalid", { status: "invalid", message: "undeclared reference to 'x'" }],
    ["still being checked", { status: "validating" }],
  ])("holds Save while the filter is %s", (_, state) => {
    h.cel = state;
    renderPage(withReplication());
    fireEvent.change(screen.getByLabelText("Filter (CEL)"), {
      target: { value: "x" },
    });
    expect(saveButton()).toBeDisabled();
  });

  it("holds Save, and says why, while changes to the bucket are blocked", () => {
    const blocked = "The bucket's owner is in the trash.";
    renderPage(withReplication(), blocked);
    fireEvent.change(screen.getByLabelText("Filter (CEL)"), {
      target: { value: FILTER },
    });
    expect(saveButton()).toBeDisabled();
    expect(saveButton()).toHaveAttribute("title", blocked);
  });

  it("offers no redrive of a bucket that does not replicate", async () => {
    h.list.mockResolvedValue(
      create(ListFailedReplicasResponseSchema, {
        replicas: [
          {
            location: { tenantId: "t", collection: "docs", key: "a.json" },
            attempts: 2,
          },
        ],
      }),
    );
    renderPage(withReplication({ enabled: false }));
    expect(
      await screen.findByRole("button", { name: "Redrive docs/a.json" }),
    ).toBeDisabled();
    expect(screen.getByRole("button", { name: "Redrive all" })).toBeDisabled();
  });

  it("no longer claims the API is not wired", () => {
    renderPage(withReplication());
    expect(screen.queryByText(/under refactor/i)).not.toBeInTheDocument();
  });
});
