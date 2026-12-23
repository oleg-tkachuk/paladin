import { describe, expect, it, vi, beforeEach } from "vitest";
import { render, screen, waitFor } from "@/test/utils";
import userEvent from "@testing-library/user-event";

// Protective net for decomposing ObjectVersionsTab (pure helpers, VersionRow,
// VersionDetailsDialog). Mock the object client + notifications; pin the
// behaviors the extraction must preserve: lazy fetch on activation, the
// row list, the details dialog, the version actions, and the empty state.
const h = vi.hoisted(() => ({
  list: vi.fn(),
  restore: vi.fn(),
  remove: vi.fn(),
  presign: vi.fn(),
  showNotification: vi.fn(),
}));

vi.mock("@/lib/connect/client", () => ({
  objectClient: {
    listObjectVersions: h.list,
    restoreObjectVersion: h.restore,
    deleteObjectVersion: h.remove,
  },
  presignClient: { presignDownload: h.presign },
}));
vi.mock("@/components/ui/Notification", () => ({
  useNotification: () => ({ showNotification: h.showNotification }),
}));

import type { Object$ } from "@/gen/paladin/data/v1/types_pb";
import {
  CURRENT_VERSION_DELETE_WARNING,
  LAST_VERSION_DELETE_BLOCKED,
  ObjectVersionsTab,
  VERSION_DELETE_VERB,
  VERSIONS_KEEP_BYTES,
} from "./ObjectVersionsTab";

const makeVersion = (id: string, isCurrent: boolean, hasBytes = true) => ({
  name: `objects/o1/versions/${id}`,
  versionId: id,
  objectId: "obj-1",
  isCurrent,
  isDeleteMarker: !hasBytes,
  hasBytes,
  createdAt: { seconds: 1000n },
  sizeBytes: 100n,
  contentType: "text/plain",
  etag: `etag-${id}`,
  checksum: { algorithm: "SHA256", value: "abcdef0123456789" },
  s3Key: `s3/${id}`,
  metadata: {},
  tags: {},
});

const object = {
  name: "objects/o1",
  key: "docs/report.txt",
  resourceVersion: "rv-1",
} as unknown as Object$;

beforeEach(() => {
  h.list.mockReset();
  h.restore.mockReset().mockResolvedValue({});
  h.remove.mockReset().mockResolvedValue({});
  h.presign
    .mockReset()
    .mockResolvedValue({ downloadUrl: { url: "https://store/v1" } });
  h.list.mockResolvedValue({
    versions: [makeVersion("v2", true), makeVersion("v1", false)],
  });
  h.showNotification.mockClear();
});

describe("ObjectVersionsTab", () => {
  it("lazily fetches versions when activated", async () => {
    render(<ObjectVersionsTab active object={object} />);
    await waitFor(() =>
      // Second arg is the Connect call options carrying the AbortSignal that
      // TanStack passes the queryFn.
      expect(h.list).toHaveBeenCalledWith(
        { parent: "objects/o1" },
        expect.anything(),
      ),
    );
  });

  it("does not fetch while inactive", () => {
    render(<ObjectVersionsTab active={false} object={object} />);
    expect(h.list).not.toHaveBeenCalled();
  });

  it("offers a restore only for an older version with bytes", async () => {
    render(<ObjectVersionsTab active object={object} />);
    await waitFor(() =>
      expect(screen.getAllByRole("button", { name: /View/ })).toHaveLength(2),
    );
    expect(screen.getAllByRole("button", { name: /Restore/ })).toHaveLength(1);
    expect(screen.getAllByRole("button", { name: /Download/ })).toHaveLength(2);
    expect(screen.getByText(VERSIONS_KEEP_BYTES)).toBeInTheDocument();
  });

  it("restores a version only once the dialog is confirmed", async () => {
    render(<ObjectVersionsTab active object={object} />);
    await userEvent.click(
      await screen.findByRole("button", { name: /Restore/ }),
    );
    expect(h.restore).not.toHaveBeenCalled();
    await userEvent.click(
      await screen.findByRole("button", { name: "Restore" }),
    );
    await waitFor(() =>
      expect(h.restore).toHaveBeenCalledWith({
        name: "objects/o1/versions/v1",
        resourceVersion: "rv-1",
      }),
    );
  });

  it("deletes a version after its verb is typed, warning for the current one", async () => {
    render(<ObjectVersionsTab active object={object} />);
    const deletes = await screen.findAllByRole("button", { name: /Delete/ });
    await userEvent.click(deletes[0]);
    expect(
      await screen.findByText(CURRENT_VERSION_DELETE_WARNING),
    ).toBeInTheDocument();
    expect(
      screen.getByText(/Version v2 of docs\/report\.txt/),
    ).toBeInTheDocument();
    const confirm = screen.getByRole("button", { name: "Delete version" });
    expect(confirm).toBeDisabled();
    await userEvent.type(
      screen.getByRole("textbox", { name: /to confirm/ }),
      VERSION_DELETE_VERB,
    );
    await userEvent.click(confirm);
    await waitFor(() =>
      expect(h.remove).toHaveBeenCalledWith({
        name: "objects/o1/versions/v2",
        resourceVersion: "rv-1",
        bypassGovernanceRetention: false,
      }),
    );
  });

  it("sends the resource version the last action answered with", async () => {
    h.restore.mockResolvedValue({ resourceVersion: "rv-2" });
    render(<ObjectVersionsTab active object={object} />);
    await userEvent.click(
      await screen.findByRole("button", { name: /Restore/ }),
    );
    await userEvent.click(
      await screen.findByRole("button", { name: "Restore" }),
    );
    await waitFor(() => expect(h.restore).toHaveBeenCalledTimes(1));
    const deletes = await screen.findAllByRole("button", { name: /Delete/ });
    await userEvent.click(deletes[1]);
    await userEvent.type(
      screen.getByRole("textbox", { name: /to confirm/ }),
      VERSION_DELETE_VERB,
    );
    await userEvent.click(
      screen.getByRole("button", { name: "Delete version" }),
    );
    await waitFor(() =>
      expect(h.remove).toHaveBeenCalledWith(
        expect.objectContaining({ resourceVersion: "rv-2" }),
      ),
    );
  });

  it("keeps the dialog open with the reason when the server refuses", async () => {
    h.restore.mockRejectedValue(new Error("object changed since it was read"));
    render(<ObjectVersionsTab active object={object} />);
    await userEvent.click(
      await screen.findByRole("button", { name: /Restore/ }),
    );
    await userEvent.click(
      await screen.findByRole("button", { name: "Restore" }),
    );
    expect(
      await screen.findByText(/object changed since it was read/),
    ).toBeInTheDocument();
  });

  it("blocks the delete of the only version with bytes, and offers none for a marker", async () => {
    h.list.mockResolvedValue({
      versions: [makeVersion("m1", true, false), makeVersion("v1", false)],
    });
    render(<ObjectVersionsTab active object={object} />);
    const deletes = await screen.findAllByRole("button", { name: /Delete/ });
    expect(deletes).toHaveLength(1);
    expect(deletes[0]).toBeDisabled();
    expect(deletes[0]).toHaveAttribute("title", LAST_VERSION_DELETE_BLOCKED);
    expect(screen.getAllByRole("button", { name: /Download/ })).toHaveLength(1);
  });

  it("downloads a version through a URL signed for it", async () => {
    const open = vi.spyOn(window, "open").mockReturnValue(null);
    render(<ObjectVersionsTab active object={object} />);
    const downloads = await screen.findAllByRole("button", {
      name: /Download/,
    });
    await userEvent.click(downloads[1]);
    await waitFor(() =>
      expect(open).toHaveBeenCalledWith("https://store/v1", "_blank"),
    );
    expect(h.presign).toHaveBeenCalledWith({
      name: "objects/o1",
      versionId: "v1",
      contentDisposition: "attachment; filename*=UTF-8''report.txt",
    });
    open.mockRestore();
  });

  it("opens the version details dialog from View", async () => {
    render(<ObjectVersionsTab active object={object} />);
    const view = await screen.findAllByRole("button", { name: /View/ });
    await userEvent.click(view[0]);
    expect(await screen.findByText("Version details")).toBeInTheDocument();
  });

  it("shows the empty state when there are no historical versions", async () => {
    h.list.mockResolvedValue({ versions: [makeVersion("v1", true)] });
    render(<ObjectVersionsTab active object={object} />);
    expect(
      await screen.findByText("No historical versions yet"),
    ).toBeInTheDocument();
  });
});

// A failed read said "No historical versions yet".
describe("ObjectVersionsTab failed read", () => {
  it("says the versions could not be loaded, not that there are none", async () => {
    h.list.mockRejectedValue(new Error("unavailable"));
    render(<ObjectVersionsTab active object={object} />);
    expect(await screen.findByRole("alert")).toHaveTextContent(
      /Versions could not be loaded/,
    );
    expect(screen.queryByText(/No historical versions yet/)).toBeNull();
  });
});
