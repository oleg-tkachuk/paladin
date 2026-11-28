import { beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import userEvent from "@testing-library/user-event";

import { render, screen, waitFor, within } from "@/test/utils";
import {
  FailedReplicaSchema,
  ListFailedReplicasResponseSchema,
  RedriveReplicasResponseSchema,
  ReplicaLocationSchema,
} from "@/gen/paladin/admin/v1/bucket_service_pb";
import { FAILED_REPLICAS_PAGE_SIZE } from "@/lib/queries/failedReplicas";

const h = vi.hoisted(() => ({
  list: vi.fn(),
  redrive: vi.fn(),
  notify: vi.fn(),
}));
vi.mock("@/lib/connect/client", () => ({
  bucketClient: { listFailedReplicas: h.list, redriveReplicas: h.redrive },
}));
vi.mock("@/components/ui/Notification", () => ({
  useNotification: () => ({ showNotification: h.notify }),
}));

import { FailedReplicas, IN_FLIGHT_LABEL } from "./FailedReplicas";

const BUCKET = "storageBackends/primary/buckets/logs";
const TENANT = "7d1e2f3a-0b4c-4d5e-8f60-718293a4b5c6";

const failed = (key: string, over: { inFlight?: boolean } = {}) =>
  create(FailedReplicaSchema, {
    location: create(ReplicaLocationSchema, {
      tenantId: TENANT,
      collection: "docs",
      key,
    }),
    attempts: 4,
    lastError: `SlowDown on ${key}`,
    nextAttemptAt: { seconds: 1_790_000_000n, nanos: 0 },
    inFlight: over.inFlight ?? false,
  });

const page = (keys: string[], next = "", inFlight = false) =>
  create(ListFailedReplicasResponseSchema, {
    replicas: keys.map((k) => failed(k, { inFlight })),
    page: { nextPageToken: next },
  });

describe("FailedReplicas", () => {
  beforeEach(() => {
    h.list.mockReset();
    h.redrive.mockReset();
    h.notify.mockReset();
  });

  it("lists the bucket's failed replicas with their attempts, error and state", async () => {
    h.list.mockResolvedValue(page(["a.json"], "", true));
    render(<FailedReplicas bucketName={BUCKET} changesBlocked={null} />);

    expect(await screen.findByText("docs/a.json")).toBeInTheDocument();
    expect(screen.getByText("SlowDown on a.json")).toBeInTheDocument();
    expect(screen.getByText("4")).toBeInTheDocument();
    expect(screen.getByText(IN_FLIGHT_LABEL)).toBeInTheDocument();
    expect(h.list).toHaveBeenCalledWith(
      {
        name: BUCKET,
        page: { pageSize: FAILED_REPLICAS_PAGE_SIZE, pageToken: "" },
      },
      expect.anything(),
    );
  });

  it("says when there are none, and offers no redrive of all", async () => {
    h.list.mockResolvedValue(page([]));
    render(<FailedReplicas bucketName={BUCKET} changesBlocked={null} />);
    expect(
      await screen.findByText(/no failed replicas/i, { exact: false }),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Redrive all" })).toBeDisabled();
  });

  it("renders a failed read as a load error, not as an empty list", async () => {
    h.list.mockRejectedValue(new Error("permission denied"));
    render(<FailedReplicas bucketName={BUCKET} changesBlocked={null} />);
    expect(await screen.findByText(/permission denied/)).toBeInTheDocument();
    expect(screen.queryByText(/no failed replicas/i)).not.toBeInTheDocument();
  });

  it("follows the page token on Show more", async () => {
    h.list
      .mockResolvedValueOnce(page(["a.json"], "tok-1"))
      .mockResolvedValueOnce(page(["b.json"]));
    render(<FailedReplicas bucketName={BUCKET} changesBlocked={null} />);
    await userEvent.click(
      await screen.findByRole("button", { name: "Show more" }),
    );
    expect(await screen.findByText("docs/b.json")).toBeInTheDocument();
    expect(h.list.mock.calls[1][0].page.pageToken).toBe("tok-1");
  });

  it("redrives one replica only after the operator confirms", async () => {
    h.list.mockResolvedValue(page(["a.json"]));
    h.redrive.mockResolvedValue(
      create(RedriveReplicasResponseSchema, { redriven: 1n }),
    );
    render(<FailedReplicas bucketName={BUCKET} changesBlocked={null} />);
    await userEvent.click(
      await screen.findByRole("button", { name: "Redrive docs/a.json" }),
    );
    expect(h.redrive).not.toHaveBeenCalled();

    const dialog = await screen.findByRole("alertdialog");
    expect(within(dialog).getByText(/docs\/a\.json/)).toBeInTheDocument();
    await userEvent.click(
      within(dialog).getByRole("button", { name: "Redrive" }),
    );
    await waitFor(() => expect(h.redrive).toHaveBeenCalledTimes(1));
    const req = h.redrive.mock.calls[0][0];
    expect(req.name).toBe(BUCKET);
    expect(req.target.case).toBe("replica");
    expect(req.target.value.key).toBe("a.json");
    await waitFor(() =>
      expect(h.notify).toHaveBeenCalledWith(
        expect.objectContaining({ type: "success" }),
      ),
    );
    // The list is read again, so the redriven row shows its new attempt.
    await waitFor(() => expect(h.list).toHaveBeenCalledTimes(2));
  });

  it("redrives every failed replica of the bucket after confirming", async () => {
    h.list.mockResolvedValue(page(["a.json", "b.json"]));
    h.redrive.mockResolvedValue(
      create(RedriveReplicasResponseSchema, { redriven: 2n }),
    );
    render(<FailedReplicas bucketName={BUCKET} changesBlocked={null} />);
    await screen.findByText("docs/a.json");
    await userEvent.click(screen.getByRole("button", { name: "Redrive all" }));
    const dialog = await screen.findByRole("alertdialog");
    await userEvent.click(
      within(dialog).getByRole("button", { name: "Redrive" }),
    );
    await waitFor(() => expect(h.redrive).toHaveBeenCalledTimes(1));
    expect(h.redrive.mock.calls[0][0].target).toEqual({
      case: "allFailed",
      value: true,
    });
  });

  it("keeps the dialog open with the reason when the redrive fails", async () => {
    h.list.mockResolvedValue(page(["a.json"]));
    h.redrive.mockRejectedValue(new Error("bucket replicas not wired"));
    render(<FailedReplicas bucketName={BUCKET} changesBlocked={null} />);
    await userEvent.click(
      await screen.findByRole("button", { name: "Redrive docs/a.json" }),
    );
    const dialog = await screen.findByRole("alertdialog");
    await userEvent.click(
      within(dialog).getByRole("button", { name: "Redrive" }),
    );
    expect(
      await within(dialog).findByText(/bucket replicas not wired/),
    ).toBeInTheDocument();
    expect(h.notify).not.toHaveBeenCalled();
  });

  it("offers no redrive while changes to the bucket are blocked", async () => {
    h.list.mockResolvedValue(page(["a.json"]));
    render(
      <FailedReplicas
        bucketName={BUCKET}
        changesBlocked="The owner is in the trash."
      />,
    );
    expect(
      await screen.findByRole("button", { name: "Redrive docs/a.json" }),
    ).toBeDisabled();
    expect(screen.getByRole("button", { name: "Redrive all" })).toBeDisabled();
  });
});
