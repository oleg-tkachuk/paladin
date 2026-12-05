import { describe, expect, it, vi, beforeEach } from "vitest";
import { render, screen, waitFor } from "@/test/utils";
import userEvent from "@testing-library/user-event";

// Protective net for decomposing ObjectVersionsTab (pure helpers, VersionRow,
// VersionDetailsDialog). Mock the object client + notifications; pin the
// behaviors the extraction must preserve: lazy fetch on activation, the
// row list, the details dialog, the history-only notice, and the empty state.
const h = vi.hoisted(() => ({
  list: vi.fn(),
  showNotification: vi.fn(),
}));

vi.mock("@/lib/connect/client", () => ({
  objectClient: {
    listObjectVersions: h.list,
  },
}));
vi.mock("@/components/ui/Notification", () => ({
  useNotification: () => ({ showNotification: h.showNotification }),
}));

import { ObjectVersionsTab, VERSIONS_HISTORY_ONLY } from "./ObjectVersionsTab";

const makeVersion = (id: string, isCurrent: boolean) => ({
  name: `objects/o1/versions/${id}`,
  versionId: id,
  objectId: "obj-1",
  isCurrent,
  isDeleteMarker: false,
  createdAt: { seconds: 1000n },
  sizeBytes: 100n,
  contentType: "text/plain",
  etag: `etag-${id}`,
  checksum: { algorithm: "SHA256", value: "abcdef0123456789" },
  s3Key: `s3/${id}`,
  metadata: {},
  tags: {},
});

// eslint-disable-next-line @typescript-eslint/no-explicit-any
const object = { name: "objects/o1", resourceVersion: "rv-1" } as any;

beforeEach(() => {
  h.list.mockReset();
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

  it("renders a row per version, with no way to restore one", async () => {
    render(<ObjectVersionsTab active object={object} />);
    await waitFor(() =>
      expect(screen.getAllByRole("button", { name: /View/ })).toHaveLength(2),
    );
    expect(screen.queryByRole("button", { name: /Restore/ })).toBeNull();
    expect(screen.getByText(VERSIONS_HISTORY_ONLY)).toBeInTheDocument();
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
