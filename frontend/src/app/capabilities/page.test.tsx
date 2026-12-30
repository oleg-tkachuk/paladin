import { beforeEach, describe, expect, it, vi } from "vitest";
import userEvent from "@testing-library/user-event";
import {
  rememberedFacets,
  render,
  screen,
  typeToConfirm,
  waitFor,
  within,
} from "@/test/utils";

const h = vi.hoisted(() => ({
  list: vi.fn(),
  tenants: vi.fn(),
  save: vi.fn(),
  push: vi.fn(),
  revoke: vi.fn(),
}));
vi.mock("@/lib/saveText", () => ({ saveText: h.save }));
vi.mock("next/navigation", () => ({
  useRouter: () => ({ push: h.push, replace: vi.fn() }),
  usePathname: () => "/capabilities",
  useSearchParams: () => new URLSearchParams(""),
}));
vi.mock("@/components/ui/Notification", () => ({
  useNotification: () => ({ showNotification: vi.fn() }),
}));
vi.mock("@/components/layout/PageHeader", () => ({ PageHeader: () => null }));
vi.mock("@/lib/connect/client", () => ({
  capabilityClient: {
    listCapabilities: h.list,
    revokeCapability: h.revoke,
  },
  tenantClient: { listTenants: h.tenants },
}));

import {
  CapabilityDisposition,
  PrincipalKind,
} from "@/gen/paladin/admin/v1/capability_service_pb";

import { SHOW_ENDED_LABEL, SHOW_MORE_LABEL } from "@/lib/table/lifecycleEmpty";
import {
  EVERY_OBJECT,
  NO_LIMIT,
} from "@/components/features/capabilities/CapabilityReach";
import { REFRESH_LABEL } from "@/components/ui/RefreshButton";
import PlatformCapabilitiesPage from "./page";
import { SAVED_FACETS_LABEL } from "@/components/ui/TableToolbar";
import { EXPORT_CSV_LABEL } from "@/components/ui/ExportCsvButton";
import { EXPORT_PAGE_SIZE } from "@/lib/table/pages";
import { CSV_BYTE_ORDER_MARK } from "@/lib/table/csv";
import { CAPABILITY_FACETS } from "@/lib/capabilityLifecycle";
import { TABLE_IDS } from "@/lib/preferences/tableIds";
import type { Lifecycle } from "@/lib/table/lifecycle";

const REVOKED_STATE: Lifecycle = "revoked";

const ACME = "0199-acme";
const CAP = {
  id: "cap-1",
  clientId: "claude-agent",
  subject: { kind: PrincipalKind.AGENT, tenantId: ACME, subject: "mcp-relay" },
  issuedAt: { seconds: 1_700_000_000n },
  expiresAt: { seconds: 1_700_000_600n },
  disposition: CapabilityDisposition.ACTIVE,
  caveats: {
    ops: ["get", "delete"],
    resourcePrefixes: [],
    resourceUris: [],
    requestCeiling: { case: "unlimitedRequests", value: true },
    budgetCeiling: { case: "unlimitedBudget", value: { currencyCode: "XXX" } },
  },
};

describe("/capabilities", () => {
  beforeEach(() => {
    window.history.replaceState(null, "", "/capabilities");
    h.list.mockReset();
    h.save.mockReset();
    h.push.mockReset();
    h.revoke.mockReset().mockResolvedValue({});
    h.tenants.mockReset().mockResolvedValue({
      tenants: [{ tenantId: ACME, slug: "acme", displayName: "Acme" }],
      page: { nextPageToken: "" },
    });
  });

  it("lists every tenant's, each under its tenant, the active ones first asked for", async () => {
    h.list.mockResolvedValue({
      capabilities: [CAP],
      page: { nextPageToken: "" },
    });
    render(<PlatformCapabilitiesPage />);
    const row = await screen.findByRole("row", { name: /mcp-relay/ });
    expect(
      within(row).getByRole("link", { name: "Acme" }).getAttribute("href"),
    ).toBe("/tenants/acme");
    expect(
      within(row).getByRole("link", { name: "mcp-relay" }).getAttribute("href"),
    ).toContain("/tenants/acme/capabilities");
    // A client id runs long; it wraps within its cell rather than pushing
    // the columns after it past the card.
    expect(within(row).getByText("claude-agent").className).toContain(
      "break-all",
    );
    expect(h.list).toHaveBeenCalledWith(
      expect.objectContaining({
        tenantId: "",
        dispositions: [CapabilityDisposition.ACTIVE],
      }),
      expect.anything(),
    );
  });

  const listed = (...capabilities: object[]) =>
    h.list.mockResolvedValue({ capabilities, page: { nextPageToken: "" } });

  // The search reads the loaded rows alone, so with more to load a principal
  // it misses is one to ask the server for.
  it("asks the server for a principal beyond the loaded rows", async () => {
    h.list.mockResolvedValue({
      capabilities: [CAP],
      page: { nextPageToken: "p2" },
    });
    render(<PlatformCapabilitiesPage />);
    await screen.findByRole("row", { name: /mcp-relay/ });
    const find = { name: "Find principals starting with “nightly”" };
    expect(screen.queryByRole("button", find)).toBeNull();
    await userEvent.type(screen.getByRole("searchbox"), " nightly ");
    await userEvent.click(await screen.findByRole("button", find));
    await waitFor(() =>
      expect(h.list).toHaveBeenLastCalledWith(
        expect.objectContaining({ subjectPrefix: "nightly" }),
        expect.anything(),
      ),
    );
    expect(window.location.search).toContain("principal=nightly");
    await userEvent.click(
      screen.getByRole("button", { name: "Every principal" }),
    );
    await waitFor(() =>
      expect(window.location.search).not.toContain("principal="),
    );
  });

  it("does not offer it once every row is loaded", async () => {
    listed(CAP);
    render(<PlatformCapabilitiesPage />);
    await screen.findByRole("row", { name: /mcp-relay/ });
    await userEvent.type(screen.getByRole("searchbox"), "nightly");
    expect(screen.queryByText(/Find principals/)).toBeNull();
  });

  it("opens the capability from anywhere on its row", async () => {
    listed(CAP);
    render(<PlatformCapabilitiesPage />);
    const row = await screen.findByRole("row", { name: /mcp-relay/ });
    await userEvent.click(within(row).getByText("get, delete"));
    expect(h.push).toHaveBeenCalledWith(
      expect.stringContaining("/tenants/acme/capabilities?id=cap-1"),
    );
  });

  it("says what each may do, and flags one without bounds", async () => {
    const tenant = "01a0f4a9-7600-77a9-862e-11ea31d523ca";
    listed(CAP, {
      ...CAP,
      id: "cap-2",
      subject: { ...CAP.subject, tenantId: tenant, subject: "narrow" },
      caveats: {
        ...CAP.caveats,
        ops: ["get"],
        resourcePrefixes: [`object://${tenant}/docs/reports/`],
        requestCeiling: { case: "maxRequests", value: 5n },
      },
    });
    render(<PlatformCapabilitiesPage />);
    const wide = await screen.findByRole("row", { name: /mcp-relay/ });
    expect(within(wide).getByText(EVERY_OBJECT)).toBeInTheDocument();
    expect(within(wide).getByText(NO_LIMIT)).toBeInTheDocument();
    const narrow = screen.getByRole("row", { name: /narrow/ });
    expect(within(narrow).getByText("docs · reports/")).toBeInTheDocument();
    expect(within(narrow).queryByText(EVERY_OBJECT)).toBeNull();
    expect(within(narrow).queryByText(NO_LIMIT)).toBeNull();
  });

  it("revokes several with one confirmation, and reads the list again", async () => {
    listed(CAP, { ...CAP, id: "cap-2" });
    render(<PlatformCapabilitiesPage />);
    await userEvent.click(
      await screen.findByRole("checkbox", { name: /Select every active/ }),
    );
    await userEvent.click(screen.getByRole("button", { name: "Revoke…" }));
    expect(
      screen.getByRole("alertdialog", { name: "Revoke 2 capabilities?" }),
    ).toBeInTheDocument();
    const reads = h.list.mock.calls.length;
    await typeToConfirm("revoke");
    await userEvent.click(screen.getByRole("button", { name: "Revoke" }));
    await waitFor(() =>
      expect(h.revoke.mock.calls.map(([r]) => r.id)).toEqual([
        "cap-1",
        "cap-2",
      ]),
    );
    await waitFor(() =>
      expect(h.list.mock.calls.length).toBeGreaterThan(reads),
    );
  });

  it.each([
    [CapabilityDisposition.ACTIVE, "Revoke…"],
    [CapabilityDisposition.EXPIRED, "Record as revoked…"],
    [CapabilityDisposition.REVOKED, null],
  ])("offers for disposition %s the revoke %s", async (disposition, item) => {
    listed({ ...CAP, disposition });
    render(<PlatformCapabilitiesPage />);
    await userEvent.click(
      await screen.findByRole("button", { name: /Actions for capability/ }),
    );
    expect(
      screen.getByRole("menuitem", { name: "Open capability" }),
    ).toBeInTheDocument();
    const revokes = screen.queryAllByRole("menuitem", { name: /revoke/i });
    expect(revokes.map((r) => r.textContent)).toEqual(item ? [item] : []);
  });

  it("reads the list again on Refresh", async () => {
    listed(CAP);
    render(<PlatformCapabilitiesPage />);
    await screen.findByRole("row", { name: /mcp-relay/ });
    const reads = h.list.mock.calls.length;
    await userEvent.click(screen.getByRole("button", { name: REFRESH_LABEL }));
    await waitFor(() =>
      expect(h.list.mock.calls.length).toBeGreaterThan(reads),
    );
  });

  // Paged on the server: the remembered choice is what the page asks for.
  it("asks for the states chosen on an earlier visit", async () => {
    h.list.mockResolvedValue({
      capabilities: [CAP],
      page: { nextPageToken: "" },
    });
    render(<PlatformCapabilitiesPage />, {
      preferences: rememberedFacets(TABLE_IDS.capabilities, {
        [CAPABILITY_FACETS[0].id]: [REVOKED_STATE],
      }),
    });
    await screen.findByRole("row", { name: /mcp-relay/ });
    expect(h.list).toHaveBeenCalledWith(
      expect.objectContaining({
        dispositions: [CapabilityDisposition.REVOKED],
      }),
      expect.anything(),
    );
    expect(screen.getByText(SAVED_FACETS_LABEL)).toBeInTheDocument();
  });

  it("names a tenant it cannot find by its id", async () => {
    h.tenants.mockResolvedValue({ tenants: [], page: { nextPageToken: "" } });
    h.list.mockResolvedValue({
      capabilities: [CAP],
      page: { nextPageToken: "" },
    });
    render(<PlatformCapabilitiesPage />);
    const row = await screen.findByRole("row", { name: /mcp-relay/ });
    expect(within(row).getByRole("link", { name: ACME })).toBeInTheDocument();
  });

  it("says what the list is for when there is none", async () => {
    h.list.mockResolvedValue({ capabilities: [], page: { nextPageToken: "" } });
    render(<PlatformCapabilitiesPage />);
    expect(await screen.findByText("No active capabilities.")).toBeVisible();
    await userEvent.click(
      screen.getByRole("button", { name: SHOW_ENDED_LABEL }),
    );
    expect(await screen.findByText("No capabilities yet.")).toBeVisible();
  });

  // The search reads the loaded rows alone; "none match" would be a false
  // all-clear about a live credential on the next page.
  it("says which rows a search without a match looked at", async () => {
    h.list.mockResolvedValue({
      capabilities: [CAP],
      page: { nextPageToken: "p2" },
    });
    render(<PlatformCapabilitiesPage />);
    await screen.findByRole("row", { name: /mcp-relay/ });
    await userEvent.type(screen.getByRole("searchbox"), "absent");
    expect(
      screen.getByText("No match in the first 1 capabilities."),
    ).toBeVisible();
    await userEvent.click(
      screen.getAllByRole("button", { name: SHOW_MORE_LABEL })[0],
    );
    expect(h.list).toHaveBeenLastCalledWith(
      expect.objectContaining({
        page: expect.objectContaining({ pageToken: "p2" }),
      }),
      expect.anything(),
    );
  });

  // A tenant admin is refused every tenant's; the page says why rather than
  // showing an empty list.
  it("says why the list could not be read", async () => {
    h.list.mockRejectedValue(
      new Error("listing every tenant's capabilities requires platform.admin"),
    );
    render(<PlatformCapabilitiesPage />);
    expect(
      await screen.findByText(/requires platform.admin/),
    ).toBeInTheDocument();
  });

  describe("export", () => {
    const cap = (id: string, subject: string) => ({
      ...CAP,
      id,
      subject: { ...CAP.subject, subject },
    });
    const saved = () =>
      (h.save.mock.calls[0][0] as string).replace(CSV_BYTE_ORDER_MARK, "");

    it("writes the rows shown when every page is loaded", async () => {
      h.list.mockResolvedValue({
        capabilities: [CAP],
        page: { nextPageToken: "" },
      });
      render(<PlatformCapabilitiesPage />);
      await screen.findByRole("row", { name: /mcp-relay/ });
      await userEvent.click(
        screen.getByRole("button", { name: EXPORT_CSV_LABEL }),
      );
      await waitFor(() => expect(h.save).toHaveBeenCalledTimes(1));
      const [header, row] = saved().split("\r\n");
      expect(header).toBe(
        '"Tenant","Acts as","Can do","Through","State","Issued","Expires"',
      );
      expect(row).toMatch(
        /^"Acme","mcp-relay \(.+\)","get, delete on Every object; No limit","claude-agent",/,
      );
      expect(h.list).toHaveBeenCalledTimes(1);
    });

    it("reads every page of the same states, then searches and sorts them as the list does", async () => {
      h.list
        .mockResolvedValueOnce({
          capabilities: [cap("a", "relay-b")],
          page: { nextPageToken: "more" },
        })
        .mockResolvedValueOnce({
          capabilities: [cap("a", "relay-b"), cap("x", "other")],
          page: { nextPageToken: "p2" },
        })
        .mockResolvedValueOnce({
          capabilities: [cap("c", "relay-a")],
          page: { nextPageToken: "" },
        });
      const user = userEvent.setup();
      render(<PlatformCapabilitiesPage />);
      await screen.findByRole("row", { name: /relay-b/ });
      await user.type(
        screen.getByRole("searchbox", { name: "Search capabilities" }),
        "relay",
      );
      await user.click(screen.getByRole("button", { name: "Acts as" }));
      await user.click(screen.getByRole("button", { name: EXPORT_CSV_LABEL }));
      await waitFor(() => expect(h.save).toHaveBeenCalledTimes(1));

      const [, second, third] = h.list.mock.calls.map(([req]) => req);
      expect(second).toMatchObject({
        dispositions: [CapabilityDisposition.ACTIVE],
        page: { pageSize: EXPORT_PAGE_SIZE, pageToken: "" },
      });
      expect(third).toMatchObject({ page: { pageToken: "p2" } });
      const principals = saved()
        .split("\r\n")
        .slice(1, -1)
        .map((line) => line.split('","')[1]);
      expect(principals.map((p) => p.split(" ")[0])).toEqual([
        "relay-a",
        "relay-b",
      ]);
    });
  });
});
