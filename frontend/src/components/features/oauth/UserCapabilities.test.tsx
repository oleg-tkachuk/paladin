import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  fireEvent,
  rememberedFacets,
  render,
  screen,
  waitFor,
  within,
} from "@/test/utils";

const h = vi.hoisted(() => ({
  list: vi.fn(),
  save: vi.fn(),
  revoke: vi.fn(),
}));
vi.mock("@/lib/saveText", () => ({ saveText: h.save }));
vi.mock("@/components/ui/Notification", () => ({
  useNotification: () => ({ showNotification: vi.fn() }),
}));
vi.mock("@/lib/connect/client", () => ({
  userClient: { listUserCapabilities: h.list, revokeOAuthGrant: h.revoke },
}));

import { UserCapability_State } from "@/gen/paladin/iam/v1/user_service_pb";

import { SHOW_ENDED_LABEL } from "@/lib/table/lifecycleEmpty";
import { UserCapabilities } from "./UserCapabilities";
import { SAVED_FACETS_LABEL } from "@/components/ui/TableToolbar";
import { EXPORT_CSV_LABEL } from "@/components/ui/ExportCsvButton";
import { CSV_BYTE_ORDER_MARK } from "@/lib/table/csv";
import { EXPORT_PAGE_SIZE } from "@/lib/table/pages";
import { TABLE_IDS } from "@/lib/preferences/tableIds";
import type { Lifecycle } from "@/lib/table/lifecycle";
import { USER_CAPABILITY_FACETS } from "@/lib/userCapabilities";

const REVOKED_STATE: Lifecycle = "revoked";

const USER = "tenants/t1/users/u1";
const ACTIVE = {
  id: "cap-1",
  clientId: "claude-agent",
  grantId: "grant-1",
  audience: ["paladin-data"],
  operations: ["get", "list"],
  clientName: "",
  resourcePrefixes: [],
  resourceUris: [],
  requestCeiling: { case: "unlimitedRequests", value: true },
  budgetCeiling: { case: "unlimitedBudget", value: true },
  issuedAt: { seconds: 1_700_000_000n, nanos: 0 },
  expiresAt: { seconds: 1_700_000_600n, nanos: 0 },
  state: UserCapability_State.ACTIVE,
  revocationReason: "",
};
const REVOKED = {
  ...ACTIVE,
  id: "cap-2",
  clientId: "old-agent",
  state: UserCapability_State.REVOKED,
  revocationReason: "an operator revoked the OAuth grant",
};

/** An application's heading and the capabilities under it. */
const row = async (clientId: string) =>
  (
    await screen.findByRole("rowheader", { name: new RegExp(clientId) })
  ).closest("tbody") as HTMLElement;

describe("UserCapabilities", () => {
  beforeEach(() => {
    h.list.mockReset();
  });

  it("lists what acts for the user, the active ones first asked for", async () => {
    h.list.mockResolvedValue({
      capabilities: [ACTIVE],
      page: { nextPageToken: "" },
    });
    render(<UserCapabilities userName={USER} own />);
    const r = await row(ACTIVE.clientId);
    expect(within(r).getByText("list")).toBeInTheDocument();
    expect(within(r).getByText("on Objects")).toBeInTheDocument();
    expect(h.list).toHaveBeenCalledWith(
      {
        name: USER,
        grantId: "",
        states: [UserCapability_State.ACTIVE],
        page: { pageSize: 50, pageToken: "" },
      },
      expect.anything(),
    );
  });

  // The name is the client's own word, so its id stands beside it.
  it("names the application, what it reaches and its limits", async () => {
    h.list.mockResolvedValue({
      capabilities: [
        {
          ...ACTIVE,
          clientName: "Notes agent",
          resourcePrefixes: ["object://t1/docs/"],
          requestCeiling: { case: "maxRequests", value: 5n },
        },
      ],
      page: { nextPageToken: "" },
    });
    render(<UserCapabilities userName={USER} own />);
    const r = await row("Notes agent");
    expect(within(r).getByText(ACTIVE.clientId)).toBeInTheDocument();
    expect(
      within(r).getByText("Reaches object://t1/docs/"),
    ).toBeInTheDocument();
    expect(within(r).getByText("With at most 5 requests")).toBeInTheDocument();
  });

  // Opening on the active ones and finding none is an empty list, which says
  // what it is for; clearing the state asks for every state.
  it("says what the list is for when nothing acts for the user", async () => {
    h.list.mockResolvedValue({ capabilities: [], page: { nextPageToken: "" } });
    render(<UserCapabilities userName={USER} own />);
    expect(await screen.findByText("No active capabilities.")).toBeVisible();
    expect(
      screen.getByText(/when an agent you connected starts working/),
    ).toBeInTheDocument();
    // Ended ones were not asked for, so "none yet" would be a guess.
    fireEvent.click(screen.getByRole("button", { name: SHOW_ENDED_LABEL }));
    expect(await screen.findByText("No capabilities yet.")).toBeVisible();
  });

  // The search reads the loaded rows alone; "none match" would be a false
  // all-clear about a live credential on the next page.
  it("says which rows a search without a match looked at", async () => {
    h.list.mockResolvedValue({
      capabilities: [ACTIVE],
      page: { nextPageToken: "p2" },
    });
    render(<UserCapabilities userName={USER} own />);
    await row(ACTIVE.clientId);
    fireEvent.change(screen.getByRole("searchbox"), {
      target: { value: "absent" },
    });
    expect(
      screen.getByText("No match in the first 1 capabilities."),
    ).toBeVisible();
    expect(screen.queryByText(/match your filters/)).toBeNull();
  });

  it("asks for every state once the filters are cleared", async () => {
    window.history.replaceState(null, "", "/my-capabilities?grant=grant-1");
    h.list.mockResolvedValue({ capabilities: [], page: { nextPageToken: "" } });
    render(<UserCapabilities userName={USER} own />);
    fireEvent.click(
      await screen.findByRole("button", { name: "Clear filters" }),
    );
    await waitFor(() =>
      expect(h.list).toHaveBeenLastCalledWith(
        expect.objectContaining({
          grantId: "",
          states: [
            UserCapability_State.ACTIVE,
            UserCapability_State.REVOKED,
            UserCapability_State.EXPIRED,
          ],
        }),
        expect.anything(),
      ),
    );
  });

  // The list is paged on the server: the remembered choice is what it asks for.
  it("asks for the states chosen on an earlier visit", async () => {
    h.list.mockResolvedValue({
      capabilities: [REVOKED],
      page: { nextPageToken: "" },
    });
    render(<UserCapabilities userName={USER} own />, {
      preferences: rememberedFacets(TABLE_IDS.userCapabilities, {
        [USER_CAPABILITY_FACETS[0].id]: [REVOKED_STATE],
      }),
    });
    await row(REVOKED.clientId);
    expect(h.list).toHaveBeenCalledWith(
      expect.objectContaining({ states: [UserCapability_State.REVOKED] }),
      expect.anything(),
    );
    expect(screen.getByText(SAVED_FACETS_LABEL)).toBeInTheDocument();
  });

  it("says why a revoked one was revoked", async () => {
    h.list.mockResolvedValue({
      capabilities: [REVOKED],
      page: { nextPageToken: "" },
    });
    render(<UserCapabilities userName={USER} own />);
    expect(
      within(await row(REVOKED.clientId)).getByText(REVOKED.revocationReason),
    ).toBeInTheDocument();
  });

  // The user's own grant opens on their applications page; an operator's on
  // the user's page, where the admin plane is theirs.
  it.each([
    [true, "/applications?apps.id=grant-1"],
    [false, "/users/t1/u1?apps.id=grant-1"],
  ])("links each to its grant (own: %s)", async (own, href) => {
    h.list.mockResolvedValue({
      capabilities: [ACTIVE],
      page: { nextPageToken: "" },
    });
    render(<UserCapabilities userName={USER} own={own} />);
    const link = within(await row(ACTIVE.clientId)).getByRole("link", {
      name: "Open grant",
    });
    expect(link.getAttribute("href")).toBe(href);
  });

  it("groups them by application, counted, with the latest expiry", async () => {
    const LATER = 1_700_009_000n;
    h.list.mockResolvedValue({
      capabilities: [
        ACTIVE,
        { ...ACTIVE, id: "other", clientId: "other-agent", grantId: "grant-2" },
        ...["cap-4", "cap-5", "cap-6"].map((id) => ({
          ...ACTIVE,
          id,
          expiresAt: { seconds: LATER, nanos: 0 },
        })),
      ],
      page: { nextPageToken: "" },
    });
    render(<UserCapabilities userName={USER} own />);
    const group = await row(ACTIVE.clientId);
    const heading = within(group).getByRole("rowheader");
    expect(heading).toHaveTextContent("4 capabilities, the last expiring");
    expect(heading.querySelector("time")).toHaveAttribute(
      "datetime",
      new Date(Number(LATER) * 1000).toISOString(),
    );
    expect(within(group).getAllByText("on Objects")).toHaveLength(3);
    fireEvent.click(within(group).getByRole("button", { name: "Show all 4" }));
    expect(within(group).getAllByText("on Objects")).toHaveLength(4);
    expect(
      within(await row("other-agent")).getByRole("rowheader"),
    ).toHaveTextContent("1 capability,");
  });

  it("marks what does more than read", async () => {
    h.list.mockResolvedValue({
      capabilities: [{ ...ACTIVE, operations: ["get", "delete"] }],
      page: { nextPageToken: "" },
    });
    render(<UserCapabilities userName={USER} own />);
    const group = await row(ACTIVE.clientId);
    const variant = (op: string) =>
      within(group).getByText(op).getAttribute("data-variant");
    expect(variant("delete")).toBe("warning");
    expect(variant("get")).toBe("outline");
  });

  it("revokes the application from its heading, once confirmed", async () => {
    h.revoke.mockReset().mockResolvedValue({});
    h.list.mockResolvedValue({
      capabilities: [ACTIVE],
      page: { nextPageToken: "" },
    });
    render(<UserCapabilities userName={USER} own />);
    fireEvent.click(
      within(await row(ACTIVE.clientId)).getByRole("button", {
        name: `Revoke application ${ACTIVE.clientId}…`,
      }),
    );
    const confirm = await screen.findByRole("alertdialog");
    expect(h.revoke).not.toHaveBeenCalled();
    fireEvent.click(within(confirm).getByRole("button", { name: "Revoke" }));
    await waitFor(() =>
      expect(h.revoke).toHaveBeenCalledWith({
        name: USER,
        grantId: ACTIVE.grantId,
      }),
    );
  });

  it("offers no revoke where nothing is active", async () => {
    h.list.mockResolvedValue({
      capabilities: [REVOKED],
      page: { nextPageToken: "" },
    });
    render(<UserCapabilities userName={USER} own />);
    expect(
      within(await row(REVOKED.clientId)).queryByRole("button", {
        name: /Revoke/,
      }),
    ).toBeNull();
  });

  it("narrows to the grant its link names, until told otherwise", async () => {
    window.history.replaceState(null, "", "/my-capabilities?grant=grant-1");
    h.list.mockResolvedValue({
      capabilities: [ACTIVE],
      page: { nextPageToken: "" },
    });
    render(<UserCapabilities userName={USER} own />);
    await row(ACTIVE.clientId);
    expect(h.list).toHaveBeenLastCalledWith(
      expect.objectContaining({ grantId: "grant-1" }),
      expect.anything(),
    );
    fireEvent.click(screen.getByRole("button", { name: "Every grant" }));
    await waitFor(() =>
      expect(h.list).toHaveBeenLastCalledWith(
        expect.objectContaining({ grantId: "" }),
        expect.anything(),
      ),
    );
  });

  it("reads the next page on asking", async () => {
    h.list
      .mockResolvedValueOnce({
        capabilities: [ACTIVE],
        page: { nextPageToken: "p2" },
      })
      .mockResolvedValueOnce({
        capabilities: [{ ...ACTIVE, id: "cap-3", clientId: "third-agent" }],
        page: { nextPageToken: "" },
      });
    render(<UserCapabilities userName={USER} own />);
    await row(ACTIVE.clientId);
    fireEvent.click(screen.getByRole("button", { name: "Show more" }));
    await row("third-agent");
    expect(h.list).toHaveBeenLastCalledWith(
      expect.objectContaining({
        page: expect.objectContaining({ pageToken: "p2" }),
      }),
      expect.anything(),
    );
    expect(screen.queryByRole("button", { name: "Show more" })).toBeNull();
  });

  it("says when the list cannot be read, and reads it again", async () => {
    h.list.mockRejectedValueOnce(new Error("unavailable"));
    h.list.mockResolvedValue({
      capabilities: [ACTIVE],
      page: { nextPageToken: "" },
    });
    render(<UserCapabilities userName={USER} own />);
    fireEvent.click(await screen.findByRole("button", { name: /retry/i }));
    await row(ACTIVE.clientId);
  });
});

/** The lines of the file the export saved. */
const savedLines = (save: ReturnType<typeof vi.fn>) =>
  (save.mock.calls[0][0] as string)
    .replace(CSV_BYTE_ORDER_MARK, "")
    .split("\r\n")
    .slice(0, -1);

describe("UserCapabilities export", () => {
  beforeEach(() => {
    h.save.mockReset();
    h.list.mockReset();
  });

  it("reads every page of the same listing, with a revoked one's reason", async () => {
    h.list
      .mockResolvedValueOnce({
        capabilities: [ACTIVE],
        page: { nextPageToken: "more" },
      })
      .mockResolvedValueOnce({
        capabilities: [ACTIVE],
        page: { nextPageToken: "p2" },
      })
      .mockResolvedValueOnce({
        capabilities: [REVOKED],
        page: { nextPageToken: "" },
      });
    render(<UserCapabilities userName={USER} own />);
    await row(ACTIVE.clientId);
    fireEvent.click(screen.getByRole("button", { name: EXPORT_CSV_LABEL }));
    await waitFor(() => expect(h.save).toHaveBeenCalledTimes(1));
    expect(h.list.mock.calls[1][0]).toMatchObject({
      name: USER,
      grantId: "",
      states: [UserCapability_State.ACTIVE],
      page: { pageSize: EXPORT_PAGE_SIZE, pageToken: "" },
    });
    expect(h.list.mock.calls[2][0]).toMatchObject({
      page: { pageToken: "p2" },
    });
    const [header, ...rows] = savedLines(h.save);
    expect(header).toBe(
      '"Application","Can do","Resources","Limits","State","Issued","Expires","Grant"',
    );
    expect(rows[0]).toContain('"get, list on Objects"');
    expect(rows[1]).toContain(`: ${REVOKED.revocationReason}"`);
  });
});
