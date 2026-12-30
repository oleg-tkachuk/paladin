import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  fireEvent,
  rememberedFacets,
  render,
  screen,
  waitFor,
  within,
} from "@/test/utils";
import userEvent from "@testing-library/user-event";

const h = vi.hoisted(() => ({
  list: vi.fn(),
  capabilities: vi.fn(),
  revoke: vi.fn(),
  notify: vi.fn(),
  save: vi.fn(),
}));
vi.mock("@/lib/saveText", () => ({ saveText: h.save }));
vi.mock("@/components/ui/Notification", () => ({
  useNotification: () => ({ showNotification: h.notify }),
}));
vi.mock("@/lib/connect/client", () => ({
  userClient: {
    listOAuthGrants: h.list,
    listUserCapabilities: h.capabilities,
    revokeOAuthGrant: h.revoke,
  },
}));

import { OAuthGrant_State } from "@/gen/paladin/iam/v1/user_service_pb";

import { SHOW_ENDED_LABEL } from "@/lib/table/lifecycleEmpty";
import { ConnectedApplications } from "./ConnectedApplications";
import { SAVED_FACETS_LABEL } from "@/components/ui/TableToolbar";
import { EXPORT_CSV_LABEL } from "@/components/ui/ExportCsvButton";
import { CSV_BYTE_ORDER_MARK } from "@/lib/table/csv";
import { TABLE_IDS } from "@/lib/preferences/tableIds";
import { lifecycleFacet, type Lifecycle } from "@/lib/table/lifecycle";

const STATE_FACET = lifecycleFacet(() => "active").id;
const REVOKED_STATE: Lifecycle = "revoked";

const USER = "tenants/t1/users/u1";
const GRANT = {
  id: "0199-grant",
  clientId: "paladin-e2e-agent",
  audience: "paladin-mcp",
  scopes: ["paladin.read"],
  grantedAt: { seconds: 1_700_000_000n },
  refreshedAt: { seconds: 1_700_000_600n },
  expiresAt: { seconds: 1_700_604_800n },
  state: OAuthGrant_State.ACTIVE,
};
const WRITER = {
  ...GRANT,
  id: "0199-writer",
  clientId: "writer-agent",
  scopes: ["paladin.read", "paladin.write"],
};

const REVOKED = {
  ...GRANT,
  id: "0199-revoked",
  clientId: "revoked-agent",
  grantedAt: { seconds: 1_600_000_000n },
  state: OAuthGrant_State.REVOKED,
};
const EXPIRED = {
  ...GRANT,
  id: "0199-expired",
  clientId: "expired-agent",
  state: OAuthGrant_State.EXPIRED,
};

/** The application column, top to bottom. */
const shownClients = () =>
  screen
    .getAllByRole("row")
    .slice(1)
    .map(
      (r) => within(r).getAllByRole("cell")[0].firstElementChild?.textContent,
    );

const row = (clientId: string) =>
  screen.findByRole("row", { name: new RegExp(clientId) });

describe("ConnectedApplications", () => {
  beforeEach(() => {
    h.list.mockReset();
    h.revoke.mockReset().mockResolvedValue({});
    h.capabilities
      .mockReset()
      .mockResolvedValue({ capabilities: [], page: { nextPageToken: "" } });
  });

  it("lists each application with whether it may write", async () => {
    h.list.mockResolvedValue({ grants: [GRANT, WRITER] });
    render(<ConnectedApplications userName={USER} own />);
    expect(
      within(await row(GRANT.clientId)).getByText("read only"),
    ).toBeInTheDocument();
    expect(
      within(await row(WRITER.clientId)).getByText("read & write"),
    ).toBeInTheDocument();
    // The state facet counts every state, so the ended grants come too.
    expect(h.list).toHaveBeenCalledWith(
      { name: USER, includeInactive: true },
      expect.anything(),
    );
  });

  it("shows the live grants first, and the ended ones under their state", async () => {
    h.list.mockResolvedValue({ grants: [GRANT, REVOKED, EXPIRED] });
    render(<ConnectedApplications userName={USER} own />);
    await row(GRANT.clientId);
    expect(shownClients()).toEqual([GRANT.clientId]);

    await userEvent.click(
      screen.getByRole("button", { name: "Filter by state, 1 chosen" }),
    );
    await userEvent.click(
      screen.getByRole("menuitemcheckbox", { name: /Active/ }),
    );
    await userEvent.click(
      screen.getByRole("menuitemcheckbox", { name: /Revoked/ }),
    );
    await userEvent.keyboard("{Escape}");
    expect(await row(REVOKED.clientId)).toBeInTheDocument();
    expect(shownClients()).toEqual([REVOKED.clientId]);
    // An ended grant shows its state, and offers nothing to revoke.
    const revoked = await row(REVOKED.clientId);
    expect(within(revoked).getByText("revoked")).toBeInTheDocument();
    expect(
      within(revoked).queryByRole("button", { name: /Revoke/ }),
    ).toBeNull();

    await userEvent.click(
      screen.getByRole("button", { name: "Filter by state, 1 chosen" }),
    );
    await userEvent.click(screen.getByRole("menuitem", { name: "Clear" }));
    await waitFor(() => expect(shownClients()).toHaveLength(3));
    expect(screen.getByText("3 shown")).toBeInTheDocument();
  });

  it("opens on the states chosen on an earlier visit", async () => {
    h.list.mockResolvedValue({ grants: [GRANT, REVOKED, EXPIRED] });
    render(<ConnectedApplications userName={USER} own />, {
      preferences: rememberedFacets(TABLE_IDS.connectedApplications, {
        [STATE_FACET]: [REVOKED_STATE],
      }),
    });
    await row(REVOKED.clientId);
    expect(shownClients()).toEqual([REVOKED.clientId]);
    expect(screen.getByText(SAVED_FACETS_LABEL)).toBeInTheDocument();
  });

  it("searches the application, plane and scopes", async () => {
    h.list.mockResolvedValue({ grants: [GRANT, WRITER] });
    render(<ConnectedApplications userName={USER} own />);
    await row(GRANT.clientId);
    const search = screen.getByRole("searchbox", {
      name: "Search connected applications",
    });
    fireEvent.change(search, { target: { value: "WRITE" } });
    expect(shownClients()).toEqual([WRITER.clientId]);
    expect(screen.getByText("1 of 2")).toBeInTheDocument();
    fireEvent.change(search, { target: { value: "nothing-like-it" } });
    expect(
      screen.getByText(/No applications match your filters\./),
    ).toBeInTheDocument();
  });

  it("sorts by a column, then the other way, then as listed", async () => {
    h.list.mockResolvedValue({ grants: [WRITER, GRANT] });
    render(<ConnectedApplications userName={USER} own />);
    await row(GRANT.clientId);
    const header = screen.getByRole("button", { name: /Application/ });
    fireEvent.click(header);
    expect(shownClients()).toEqual([GRANT.clientId, WRITER.clientId]);
    fireEvent.click(header);
    expect(shownClients()).toEqual([WRITER.clientId, GRANT.clientId]);
    fireEvent.click(header);
    expect(shownClients()).toEqual([WRITER.clientId, GRANT.clientId]);
  });

  it("opens an application's grant from its row, scopes spelled out", async () => {
    h.list.mockResolvedValue({ grants: [GRANT] });
    render(<ConnectedApplications userName={USER} own />);
    fireEvent.click(await row(GRANT.clientId));
    const dialog = await screen.findByRole("dialog", {
      name: "Connected application",
    });
    expect(dialog).toHaveAccessibleDescription(GRANT.clientId);
    expect(
      within(dialog).getByText("Read what your account can read"),
    ).toBeInTheDocument();
    expect(within(dialog).getByText(GRANT.audience)).toBeInTheDocument();
  });

  // GRANT runs a week, from grantedAt to expiresAt.
  it("says how long the grant is valid for", async () => {
    h.list.mockResolvedValue({ grants: [GRANT] });
    render(<ConnectedApplications userName={USER} own />);
    fireEvent.click(await row(GRANT.clientId));
    const dialog = await screen.findByRole("dialog", {
      name: "Connected application",
    });
    expect(
      within(dialog).getByText("Valid for").nextElementSibling?.textContent,
    ).toBe("7 d");
  });

  it("puts the open grant in the address, under the table's namespace", async () => {
    h.list.mockResolvedValue({ grants: [GRANT] });
    render(<ConnectedApplications userName={USER} own />);
    fireEvent.click(await row(GRANT.clientId));
    await screen.findByRole("dialog", { name: "Connected application" });
    expect(window.location.search).toBe(`?apps.id=${GRANT.id}`);
  });

  it("opens the grant a link names on load, an ended one too", async () => {
    h.list.mockResolvedValue({ grants: [GRANT, REVOKED] });
    window.history.replaceState(null, "", `/?apps.id=${REVOKED.id}`);
    render(<ConnectedApplications userName={USER} own />);
    const panel = await screen.findByRole("dialog", {
      name: "Connected application",
    });
    // The panel opens while the list is read, then shows the grant.
    await waitFor(() =>
      expect(panel).toHaveAccessibleDescription(REVOKED.clientId),
    );
    // An ended grant has nothing left to revoke.
    expect(
      within(panel).queryByRole("button", { name: "Revoke access…" }),
    ).toBeNull();
  });

  it("says none is active, and shows the ended ones on request", async () => {
    h.list.mockResolvedValue({
      grants: [{ ...GRANT, state: OAuthGrant_State.REVOKED }],
    });
    render(<ConnectedApplications userName={USER} own />);
    expect(await screen.findByText("No active applications.")).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: SHOW_ENDED_LABEL }));
    expect(await row(GRANT.clientId)).toBeInTheDocument();
  });

  it("says so when the linked grant is no longer on record", async () => {
    h.list.mockResolvedValue({ grants: [GRANT] });
    window.history.replaceState(null, "", "/?apps.id=0199-purged");
    render(<ConnectedApplications userName={USER} own />);
    expect(await screen.findByText(/No grant has this id/)).toBeInTheDocument();
  });

  it.each([
    [true, /An agent you let in through OAuth/],
    [false, /An agent this user lets in through OAuth/],
  ])("says so when no application was let in (own: %s)", async (own, text) => {
    h.list.mockResolvedValue({ grants: [] });
    render(<ConnectedApplications userName={USER} own={own} />);
    expect(await screen.findByText(text)).toBeInTheDocument();
  });

  it("revokes from the row only after it is confirmed, leaving the record shut", async () => {
    h.list.mockResolvedValue({ grants: [GRANT] });
    render(<ConnectedApplications userName={USER} own />);
    fireEvent.click(
      within(await row(GRANT.clientId)).getByRole("button", {
        name: "Revoke…",
      }),
    );
    // The row's button is the button's, not the row's: no record opens.
    expect(
      screen.queryByRole("dialog", { name: "Connected application" }),
    ).toBeNull();
    const confirm = await screen.findByRole("alertdialog");
    expect(h.revoke).not.toHaveBeenCalled();
    fireEvent.click(within(confirm).getByRole("button", { name: "Revoke" }));
    await waitFor(() =>
      expect(h.revoke).toHaveBeenCalledWith({ name: USER, grantId: GRANT.id }),
    );
    // The list is read again, so the revoked grant leaves it.
    await waitFor(() => expect(h.list).toHaveBeenCalledTimes(2));
  });

  // An operator's link leads to the tenant's list, a user's own to theirs,
  // which reads IAM alone.
  it.each([
    [false, "/tenants/t1/capabilities?session=0199-grant"],
    [true, "/my-capabilities?grant=0199-grant"],
  ])("links to the grant's capabilities (own: %s)", async (own, href) => {
    h.list.mockResolvedValue({ grants: [GRANT] });
    render(<ConnectedApplications userName={USER} own={own} />);
    fireEvent.click(await row(GRANT.clientId));
    const dialog = await screen.findByRole("dialog", {
      name: "Connected application",
    });
    const link = within(dialog).queryByRole("link", {
      name: "Exchanged under this grant",
    });
    expect(link?.getAttribute("href") ?? null).toBe(href);
  });

  it("says in the row what each may do and reach, and what it holds", async () => {
    h.list.mockResolvedValue({ grants: [GRANT, WRITER] });
    h.capabilities.mockResolvedValue({
      capabilities: [{ grantId: GRANT.id }, { grantId: GRANT.id }],
      page: { nextPageToken: "" },
    });
    render(<ConnectedApplications userName={USER} own />);
    const reader = await row(GRANT.clientId);
    expect(
      within(reader).getByText("Read what your account can read"),
    ).toBeInTheDocument();
    expect(within(reader).getByText("The MCP server")).toBeInTheDocument();
    expect(
      await within(reader).findByRole("link", {
        name: "2 active capabilities",
      }),
    ).toHaveAttribute("href", `/my-capabilities?grant=${GRANT.id}`);
    expect(
      within(await row(WRITER.clientId)).getByRole("link", {
        name: "0 active capabilities",
      }),
    ).toBeInTheDocument();
  });

  // A number read from the first page alone would understate what stops.
  it("gives no exact number when not every capability was read", async () => {
    h.list.mockResolvedValue({ grants: [GRANT, WRITER] });
    h.capabilities.mockResolvedValue({
      capabilities: [{ grantId: GRANT.id }],
      page: { nextPageToken: "p2" },
    });
    render(<ConnectedApplications userName={USER} own />);
    expect(
      await screen.findByRole("link", { name: "at least 1 active capability" }),
    ).toBeInTheDocument();
    expect(
      within(await row(WRITER.clientId)).getByRole("link", {
        name: "Capabilities",
      }),
    ).toBeInTheDocument();
  });

  it("says before a revoke what stops and when it was last refreshed", async () => {
    h.list.mockResolvedValue({ grants: [GRANT] });
    h.capabilities.mockResolvedValue({
      capabilities: [{ grantId: GRANT.id }],
      page: { nextPageToken: "" },
    });
    render(<ConnectedApplications userName={USER} own />);
    await screen.findByRole("link", { name: "1 active capability" });
    fireEvent.click(screen.getByRole("button", { name: "Revoke…" }));
    expect(await screen.findByRole("alertdialog")).toHaveTextContent(
      /Now: 1 active capability, last refreshed /,
    );
  });

  it("revokes every live one, hidden by a search or not, and no ended one", async () => {
    h.list.mockResolvedValue({ grants: [GRANT, WRITER, REVOKED] });
    render(<ConnectedApplications userName={USER} own />);
    await row(GRANT.clientId);
    fireEvent.change(screen.getByRole("searchbox"), {
      target: { value: WRITER.clientId },
    });
    fireEvent.click(screen.getByRole("button", { name: "Revoke all…" }));
    const confirm = await screen.findByRole("alertdialog", {
      name: "Revoke 2 applications?",
    });
    expect(within(confirm).getByText(new RegExp(GRANT.clientId))).toBeVisible();
    expect(
      within(confirm).getByText(new RegExp(WRITER.clientId)),
    ).toBeVisible();
    fireEvent.click(within(confirm).getByRole("button", { name: "Revoke" }));
    await waitFor(() =>
      expect(h.revoke.mock.calls.map(([r]) => r.grantId)).toEqual([
        GRANT.id,
        WRITER.id,
      ]),
    );
  });

  it("stays open and says how far it got when a revoke fails", async () => {
    h.list.mockResolvedValue({ grants: [GRANT, WRITER] });
    h.revoke
      .mockResolvedValueOnce({})
      .mockRejectedValueOnce(new Error("unavailable"));
    render(<ConnectedApplications userName={USER} own />);
    await row(GRANT.clientId);
    fireEvent.click(screen.getByRole("button", { name: "Revoke all…" }));
    const confirm = await screen.findByRole("alertdialog");
    fireEvent.click(within(confirm).getByRole("button", { name: "Revoke" }));
    expect(
      await within(confirm).findByText(/1 of 2 revoked, then: unavailable/),
    ).toBeVisible();
  });

  it("offers no revoke of all for a single one", async () => {
    h.list.mockResolvedValue({ grants: [GRANT, REVOKED] });
    render(<ConnectedApplications userName={USER} own />);
    await row(GRANT.clientId);
    expect(screen.queryByRole("button", { name: "Revoke all…" })).toBeNull();
  });

  it("revokes from the record", async () => {
    h.list.mockResolvedValue({ grants: [GRANT] });
    render(<ConnectedApplications userName={USER} own />);
    fireEvent.click(await row(GRANT.clientId));
    const dialog = await screen.findByRole("dialog", {
      name: "Connected application",
    });
    fireEvent.click(
      within(dialog).getByRole("button", { name: "Revoke access…" }),
    );
    const confirm = await screen.findByRole("alertdialog");
    fireEvent.click(within(confirm).getByRole("button", { name: "Revoke" }));
    await waitFor(() =>
      expect(h.revoke).toHaveBeenCalledWith({ name: USER, grantId: GRANT.id }),
    );
  });
});

/** The lines of the file the export saved. */
const savedLines = (save: ReturnType<typeof vi.fn>) =>
  (save.mock.calls[0][0] as string)
    .replace(CSV_BYTE_ORDER_MARK, "")
    .split("\r\n")
    .slice(0, -1);

describe("ConnectedApplications export", () => {
  it("writes the grants the list shows, with absolute times", async () => {
    h.save.mockReset();
    h.list.mockReset().mockResolvedValue({ grants: [GRANT, WRITER] });
    render(<ConnectedApplications userName={USER} own />);
    await row(GRANT.clientId);
    fireEvent.click(screen.getByRole("button", { name: EXPORT_CSV_LABEL }));
    await waitFor(() => expect(h.save).toHaveBeenCalledTimes(1));
    const [header, ...rows] = savedLines(h.save);
    expect(header).toBe(
      '"Application","Access","State","Reaches","Granted","Last refreshed"',
    );
    expect(rows).toHaveLength(2);
    expect(rows.join("\n")).toContain('"read & write"');
    expect(rows.join("\n")).toMatch(/"\d{4}-\d{2}-\d{2} /);
  });
});
