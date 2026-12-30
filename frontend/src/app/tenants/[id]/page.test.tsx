import { beforeEach, describe, expect, it, vi } from "vitest";
import { ConnectError, Code } from "@connectrpc/connect";
import userEvent from "@testing-library/user-event";

import { render, screen, waitFor, within } from "@/test/utils";

const h = vi.hoisted(() => ({
  listAuditLog: vi.fn(async () => ({ entries: [] as unknown[] })),
  getQuota: vi.fn(),
  getBudget: vi.fn(async () => ({})),
  getEffectivePolicy: vi.fn(async () => ({
    layers: [{ source: "built-in", frozen: false }],
  })),
  trashed: false,
  listAccessibleBuckets: vi.fn(async () => ({
    buckets: [{ bucketId: "own" }, { bucketId: "granted" }],
  })),
}));
vi.mock("@/lib/connect/client", () => ({
  bucketClient: { listAccessibleBuckets: h.listAccessibleBuckets },
  collectionClient: {
    listCollections: vi.fn(async () => ({ collections: [] })),
  },
  tenantBudgetClient: { getTenantBudget: h.getBudget },
  tenantClient: { getTenant: vi.fn(async () => ({})) },
  auditClient: { listAuditLog: h.listAuditLog },
  quotaClient: { getQuota: h.getQuota },
  policyClient: { getEffectivePolicy: h.getEffectivePolicy },
  userSettingsClient: {
    getMine: vi.fn(async () => ({ preferences: {} })),
    updateMine: vi.fn(),
  },
}));
vi.mock("@/context/AuthContext", () => ({
  useAuth: () => ({ user: { roles: ["platform.admin"] } }),
}));
vi.mock("next/navigation", () => ({
  useSearchParams: () => new URLSearchParams(),
}));
vi.mock("./StorageMigrationCard", () => ({ StorageMigrationCard: () => null }));
vi.mock("./tenant-context", () => ({
  useTenantChangesBlocked: () => null,
  useTenant: () => ({
    tenantId: "t-1",
    slug: "acme",
    displayName: "Acme",
    trashed: h.trashed,
  }),
}));

import TenantOverviewPage from "./page";

beforeEach(() => {
  h.trashed = false;
  h.getQuota.mockReset().mockImplementation(async () => {
    throw new ConnectError("no quota", Code.NotFound);
  });
});

// Recent activity is the tenant's trail as the server selects it. A CEL
// filter over one page of the whole log showed nothing for a tenant whose
// entries were not among the newest, and missed its collections' rows.
describe("TenantOverviewPage recent activity", () => {
  it("asks for the tenant's trail, not a filtered page of the log", async () => {
    render(<TenantOverviewPage />);
    await waitFor(() => expect(h.listAuditLog).toHaveBeenCalled());
    const [req] = h.listAuditLog.mock.calls[0] as unknown as [
      { tenantId?: string; filter?: string },
    ];
    expect(req.tenantId).toBe("t-1");
    expect(req.filter ?? "").toBe("");
  });

  const entry = (entryId: string, action: string, over = {}) => ({
    entryId,
    action,
    actorSubject: "system:bootstrap",
    actorTenantId: "",
    errorMessage: "",
    resourceName: "tenants/t-1/collections/invoices",
    ...over,
  });
  const SETTINGS = "/paladin.iam.v1.UserSettingsService/UpdateMine";
  const UPDATE = "/paladin.admin.v1.TenantService/UpdateTenant";

  // The console saves settings as its user browses, which changes nothing in
  // the tenant.
  it("leaves saved settings out, reading on past a page of them", async () => {
    h.listAuditLog
      .mockResolvedValueOnce({
        entries: [entry("s1", SETTINGS), entry("s2", SETTINGS)],
        page: { nextPageToken: "p2" },
      } as never)
      .mockResolvedValueOnce({ entries: [entry("e1", UPDATE)] });
    render(<TenantOverviewPage />);
    const link = await screen.findByRole("link", { name: "Update tenant" });
    expect(link).toHaveAttribute("href", "/audit?id=e1");
    expect(link).toHaveAttribute("title", UPDATE);
    expect(screen.getByTitle("tenants/t-1/collections/invoices")).toBeVisible();
    expect(screen.queryByText(/Update mine/)).toBeNull();
    const panel = screen.getByRole("region", { name: "Tenant status" });
    expect(panel).toHaveTextContent("Update tenant");
  });

  it("says why the trail did not load, and reads it again", async () => {
    h.listAuditLog.mockRejectedValueOnce(
      new ConnectError("denied", Code.PermissionDenied),
    );
    render(<TenantOverviewPage />);
    expect(await screen.findByRole("alert")).toHaveTextContent(
      /Recent activity could not be loaded.*denied/,
    );
    h.listAuditLog.mockResolvedValueOnce({ entries: [entry("e1", UPDATE)] });
    await userEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(
      await screen.findByRole("link", { name: "Update tenant" }),
    ).toBeInTheDocument();
  });
});

// ADR-0032: the Buckets tab lists owned and granted buckets, so the tile
// counts the same set rather than only the ones the tenant owns.
describe("TenantOverviewPage bucket count", () => {
  it("counts the buckets the tenant may bind to", async () => {
    render(<TenantOverviewPage />);
    await waitFor(() =>
      expect(h.listAccessibleBuckets).toHaveBeenCalledWith(
        expect.objectContaining({ tenant: "tenants/t-1" }),
      ),
    );
    expect(await screen.findByText("owned or granted")).toBeInTheDocument();
    const tile = screen.getByText("owned or granted").closest("a")!;
    await waitFor(() => expect(tile).toHaveTextContent("2"));
  });
});

// A count that could not be read is unknown, not zero: "0 buckets" for a
// failed read tells an operator the tenant has none.
describe("TenantOverviewPage failed count", () => {
  it("shows no number for a list that failed", async () => {
    h.listAccessibleBuckets.mockRejectedValueOnce(new Error("unavailable"));
    render(<TenantOverviewPage />);
    const tile = (await screen.findByText("owned or granted")).closest("a")!;
    await waitFor(() => expect(tile).toHaveTextContent("—"));
    expect(tile).not.toHaveTextContent(/^0|\b0\b/);
  });

  it("counts every page of the list", async () => {
    h.listAccessibleBuckets
      .mockResolvedValueOnce({
        buckets: [{ bucketId: "a" }],
        page: { nextPageToken: "p2" },
      } as never)
      .mockResolvedValueOnce({
        buckets: [{ bucketId: "b" }, { bucketId: "c" }],
      });
    render(<TenantOverviewPage />);
    const tile = (await screen.findByText("owned or granted")).closest("a")!;
    await waitFor(() => expect(tile).toHaveTextContent("3"));
  });
});

// After Argo CD's status panel: the facts the page leads with, each in the
// shared status tones.
describe("TenantOverviewPage status panel", () => {
  const card = async (title: string) => {
    const panel = await screen.findByRole("region", { name: "Tenant status" });
    return within(panel)
      .getByText(title)
      .closest('[data-slot="status-card"]') as HTMLElement;
  };

  it("reads a frozen tenant as suspended, with the way out", async () => {
    h.trashed = true;
    render(<TenantOverviewPage />);
    const health = await card("Health");
    expect(health).toHaveAttribute("data-tone", "suspended");
    expect(within(health).getByText("Frozen")).toBeVisible();
    expect(within(health).getByRole("link")).toHaveAttribute("href", "/trash");
  });

  it("tells a budget that could not be read from one never set", async () => {
    h.getBudget.mockRejectedValueOnce(
      new ConnectError("down", Code.Unavailable),
    );
    const { unmount } = render(<TenantOverviewPage />);
    await waitFor(async () =>
      expect(await card("Budget")).toHaveTextContent(
        "The budget could not be read.",
      ),
    );
    unmount();
    h.getBudget.mockRejectedValueOnce(new ConnectError("none", Code.NotFound));
    render(<TenantOverviewPage />);
    await waitFor(async () =>
      expect(await card("Budget")).toHaveTextContent("No budget"),
    );
  });

  it("stands the quota by its fullest cap", async () => {
    h.getQuota.mockResolvedValueOnce({
      maxTotalBytes: 100n,
      maxObjectCount: 10n,
      usage: { totalBytes: 10n, objectCount: 10n },
    });
    render(<TenantOverviewPage />);
    const quota = await card("Quota");
    await waitFor(() => expect(quota).toHaveAttribute("data-tone", "danger"));
    expect(within(quota).getByText("At limit")).toBeVisible();
  });

  it("names the last change, and a frozen policy layer", async () => {
    h.listAuditLog.mockResolvedValueOnce({
      entries: [
        {
          entryId: "e1",
          action: "/paladin.admin.v1.TenantService/UpdateTenant",
          actorSubject: "system:bootstrap",
          actorTenantId: "",
          errorMessage: "",
        },
      ],
    });
    h.getEffectivePolicy.mockResolvedValueOnce({
      layers: [
        { source: "built-in", frozen: false },
        { source: "tenants/t-1", frozen: true },
      ],
    });
    render(<TenantOverviewPage />);
    const last = await card("Last change");
    await waitFor(() => expect(last).toHaveTextContent("Update tenant"));
    expect(last).toHaveAttribute("data-tone", "success");
    expect(within(last).getByRole("link")).toHaveAttribute(
      "href",
      "/tenants/acme/history",
    );
    const policy = await card("Policy");
    await waitFor(() => expect(policy).toHaveAttribute("data-tone", "danger"));
  });
});

// Buckets, collections, budget and policies each stood on the page two or
// three times over.
describe("TenantOverviewPage links", () => {
  it("links to each of the tenant's pages once", async () => {
    render(<TenantOverviewPage />);
    await screen.findByText("owned or granted");
    for (const tab of ["buckets", "collections", "budget", "policies"]) {
      expect(
        document.querySelectorAll(`a[href="/tenants/acme/${tab}"]`),
      ).toHaveLength(1);
    }
  });
});

describe("TenantOverviewPage actions", () => {
  it("leads to what is done to a tenant most", async () => {
    render(<TenantOverviewPage />);
    await userEvent.click(
      screen.getByRole("button", { name: "Actions for acme" }),
    );
    expect(
      screen
        .getAllByRole("menuitem")
        .map((i) => [i.textContent, i.getAttribute("href")]),
    ).toEqual([
      ["Issue capability", "/tenants/acme/capabilities"],
      ["New M2M token", "/tenants/acme/m2m-tokens"],
      ["Edit policy", "/policies?target=tenants%2Ft-1"],
      ["Set budget", "/tenants/acme/budget"],
    ]);
  });
});
