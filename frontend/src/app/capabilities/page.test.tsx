import { beforeEach, describe, expect, it, vi } from "vitest";
import userEvent from "@testing-library/user-event";
import {
  rememberedFacets,
  render,
  screen,
  waitFor,
  within,
} from "@/test/utils";

const h = vi.hoisted(() => ({
  list: vi.fn(),
  tenants: vi.fn(),
  save: vi.fn(),
}));
vi.mock("@/lib/saveText", () => ({ saveText: h.save }));
vi.mock("next/navigation", () => ({
  useRouter: () => ({ push: vi.fn(), replace: vi.fn() }),
  usePathname: () => "/capabilities",
  useSearchParams: () => new URLSearchParams(""),
}));
vi.mock("@/components/layout/PageHeader", () => ({ PageHeader: () => null }));
vi.mock("@/lib/connect/client", () => ({
  capabilityClient: { listCapabilities: h.list },
  tenantClient: { listTenants: h.tenants },
}));

import {
  CapabilityDisposition,
  PrincipalKind,
} from "@/gen/paladin/admin/v1/capability_service_pb";

import { SHOW_ENDED_LABEL, SHOW_MORE_LABEL } from "@/lib/table/lifecycleEmpty";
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
};

describe("/capabilities", () => {
  beforeEach(() => {
    window.history.replaceState(null, "", "/capabilities");
    h.list.mockReset();
    h.save.mockReset();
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
        '"Tenant","Principal","Client","State","Issued","Expires"',
      );
      expect(row).toMatch(/^"Acme","mcp-relay \(.+\)","claude-agent",/);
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
      await user.click(screen.getByRole("button", { name: /Principal/ }));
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
