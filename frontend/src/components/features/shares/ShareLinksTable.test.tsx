import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";

import { ShareLinkState } from "@/gen/paladin/data/v1/share_link_service_pb";

const h = vi.hoisted(() => ({
  list: vi.fn(),
  revoke: vi.fn(),
  showNotification: vi.fn(),
}));
vi.mock("@/lib/connect/client", () => ({
  shareLinkClient: { listShareLinks: h.list, revokeShareLink: h.revoke },
}));
vi.mock("@/components/ui/Notification", () => ({
  useNotification: () => ({ showNotification: h.showNotification }),
}));

import { ShareLinksTable } from "./ShareLinksTable";

const ACTIVE = {
  name: "tenants/t-1/shareLinks/l-1",
  object: "tenants/t-1/collections/c/objects/o-1",
  state: ShareLinkState.ACTIVE,
  downloads: 2n,
  maxDownloads: 5n,
  createdBy: "user:ana",
  note: "for the auditors",
  versionCurrent: true,
};
const REVOKED = {
  ...ACTIVE,
  name: "tenants/t-1/shareLinks/l-2",
  state: ShareLinkState.REVOKED,
  maxDownloads: undefined,
};

function show(collection?: string) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={qc}>
      <ShareLinksTable scope={{ tenantId: "t-1", collection }} />
    </QueryClientProvider>,
  );
}

describe("ShareLinksTable", () => {
  beforeEach(() => {
    h.list.mockReset();
    h.revoke.mockReset();
    h.showNotification.mockReset();
  });

  it("lists the scope's links with downloads used of the limit", async () => {
    h.list.mockResolvedValue({ shareLinks: [ACTIVE, REVOKED] });
    show("tenants/t-1/collections/c");
    expect(await screen.findByText("2 of 5")).toBeInTheDocument();
    expect(screen.getByText("2")).toBeInTheDocument();
    expect(screen.getByText("Revoked")).toBeInTheDocument();
    expect(h.list.mock.calls[0][0]).toMatchObject({
      parent: "tenants/t-1",
      collection: "tenants/t-1/collections/c",
    });
    // Only the live link offers Revoke.
    expect(screen.getAllByRole("button", { name: "Revoke" })).toHaveLength(1);
  });

  it("marks a live link that serves a version no longer current", async () => {
    const older = {
      ...ACTIVE,
      name: "tenants/t-1/shareLinks/l-3",
      versionCurrent: false,
    };
    const orphaned = {
      ...older,
      name: "tenants/t-1/shareLinks/l-4",
      state: ShareLinkState.ORPHANED,
    };
    h.list.mockResolvedValue({ shareLinks: [ACTIVE, older, orphaned] });
    show();
    expect(await screen.findByText("Version gone")).toBeInTheDocument();
    // Only the live one: an orphaned link serves nothing at all.
    expect(screen.getAllByText("Older version")).toHaveLength(1);
  });

  it("revokes a link after the confirmation", async () => {
    h.list.mockResolvedValue({ shareLinks: [ACTIVE] });
    h.revoke.mockResolvedValue({});
    show();
    fireEvent.click(await screen.findByRole("button", { name: "Revoke" }));
    const dialog = await screen.findByRole("alertdialog");
    fireEvent.change(dialog.querySelector("input")!, {
      target: { value: "revoke" },
    });
    fireEvent.click(
      Array.from(dialog.querySelectorAll("button")).find(
        (b) => b.textContent === "Revoke",
      )!,
    );
    await waitFor(() =>
      expect(h.revoke).toHaveBeenCalledWith({ name: ACTIVE.name }),
    );
  });

  it("keeps the dialog open with the reason when the revoke is refused", async () => {
    h.list.mockResolvedValue({ shareLinks: [ACTIVE] });
    h.revoke.mockRejectedValue(new Error("denied by policy"));
    show();
    fireEvent.click(await screen.findByRole("button", { name: "Revoke" }));
    const dialog = await screen.findByRole("alertdialog");
    fireEvent.change(within(dialog).getByRole("textbox"), {
      target: { value: "revoke" },
    });
    fireEvent.click(within(dialog).getByRole("button", { name: "Revoke" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent(
      "denied by policy",
    );
  });

  it("says what to do about a list that may not be read", async () => {
    h.list.mockRejectedValue(
      new ConnectError("no such role", Code.PermissionDenied),
    );
    show();
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "A platform admin can grant one that does.",
    );
  });
});
