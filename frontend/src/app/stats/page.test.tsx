import { beforeEach, describe, expect, it, vi } from "vitest";
import userEvent from "@testing-library/user-event";
import { render, screen, within } from "@/test/utils";

// The page is one RPC deep: mock adminSystemClient.getPlatformStats and assert
// on what the operator actually reads off the screen.
const h = vi.hoisted(() => ({
  getPlatformStats: vi.fn(),
  listPlatformStatsTenants: vi.fn(),
}));
vi.mock("@/context/AuthContext", () => ({
  useAuth: () => ({ user: null }),
}));
vi.mock("@/lib/connect/client", () => ({
  adminSystemClient: {
    getPlatformStats: h.getPlatformStats,
    listPlatformStatsTenants: h.listPlatformStatsTenants,
  },
}));
// PageHeader renders Breadcrumbs, which reads the router — stub navigation
// rather than the header itself so the page's own title stays under test.
vi.mock("next/navigation", () => ({
  useRouter: () => ({ push: vi.fn(), replace: vi.fn() }),
  usePathname: () => "/stats",
  useSearchParams: () => new URLSearchParams(""),
}));

import StatsPage from "./page";
import { UNATTRIBUTED_SUFFIX } from "./SignalTenantsSheet";
import { OWNER_ONLY_BUCKETS_LABEL } from "./bucketLabels";
import { PlatformStatsSignal } from "@/gen/paladin/admin/v1/system_service_pb";

const state = (s: string, count: bigint, bytes: bigint) => ({
  $typeName: "paladin.admin.v1.ObjectStateStat",
  state: s,
  count,
  bytes,
});

function response(overrides: Record<string, unknown> = {}) {
  return {
    $typeName: "paladin.admin.v1.GetPlatformStatsResponse",
    tenants: {
      total: 4n,
      active: 3n,
      trashed: 1n,
      sharedLayout: 2n,
      dedicatedLayout: 1n,
      withoutDefaultBinding: 1n,
    },
    backends: {
      total: 2n,
      enabled: 1n,
      disabled: 1n,
      readOnly: 0n,
      maintenance: 0n,
      byKind: { "s3-compatible": 1n, "aws-s3": 1n },
    },
    buckets: {
      total: 5n,
      byProvisionState: { ready: 4n, failed: 1n },
      byBackend: { primary: 5n },
      tenantOwned: 2n,
      shared: 3n,
      versioningEnabled: 1n,
      objectLockEnabled: 0n,
      replicationEnabled: 0n,
    },
    collections: { total: 7n, byBackend: { primary: 7n }, unbound: 2n },
    users: { total: 9n, disabled: 1n },
    rls: rlsStats(),
    collectedAt: undefined,
    ...overrides,
  };
}

// The worker-proxied half. One availability flag covers all five censuses
// because they share a single source and therefore fail together.
function rlsStats(overrides: Record<string, unknown> = {}) {
  return {
    $typeName: "paladin.admin.v1.RLSStats",
    available: true,
    objects: {
      states: [state("AVAILABLE", 12n, 3000n), state("PENDING", 1n, 0n)],
      totalCount: 13n,
      totalBytes: 3000n,
      tenants: [
        {
          $typeName: "paladin.admin.v1.TenantObjectStats",
          tenantId: "11111111-1111-1111-1111-111111111111",
          slug: "acme-prod",
          displayName: "Acme Production",
          states: [state("AVAILABLE", 12n, 3000n)],
          totalCount: 12n,
          totalBytes: 3000n,
        },
      ],
      tenantsTruncated: 0n,
    },
    quotas: {
      total: 2n,
      tenantScoped: 2n,
      bucketScoped: 0n,
      withLimits: 2n,
      atLimit: 1n,
      nearLimit: 1n,
      usageObjectCount: 20n,
      usageTotalBytes: 5000n,
    },
    capabilities: {
      total: 6n,
      active: 3n,
      expired: 2n,
      revoked: 1n,
      delegated: 1n,
      expiringSoon: 1n,
      byPrincipalKind: { service_account: 3n },
    },
    apiTokens: {
      total: 4n,
      active: 2n,
      expired: 1n,
      revoked: 1n,
      expiringSoon: 1n,
      neverUsed: 1n,
    },
    subscriptions: {
      total: 3n,
      enabled: 2n,
      disabled: 1n,
      withFilter: 1n,
      bySinkKind: { http: 2n },
    },
    ...overrides,
  };
}

describe("StatsPage", () => {
  beforeEach(() => {
    h.getPlatformStats.mockReset();
    h.listPlatformStatsTenants.mockReset();
  });

  it("renders the inventory census and the per-tenant object table", async () => {
    h.getPlatformStats.mockResolvedValue(response());
    render(<StatsPage />);

    // Headline strip: active tenants, not the total (trashed rows are a
    // separate, secondary number). findBy — the strip replaces skeletons
    // only once the RPC resolves.
    expect(await screen.findByText("1 in trash")).toBeInTheDocument();
    expect(
      screen.getByRole("heading", { level: 1, name: "Statistics" }),
    ).toBeInTheDocument();
    expect(screen.getByText("2 unbound")).toBeInTheDocument();

    // Per-tenant row is labelled by slug, with the display name beneath.
    expect(screen.getByText("acme-prod")).toBeInTheDocument();
    expect(screen.getByText("Acme Production")).toBeInTheDocument();

    // Rollup row totals the fleet.
    expect(
      screen.getByRole("cell", { name: "All tenants" }),
    ).toBeInTheDocument();
  });

  // ADR-0032: every bucket has an owner, so "tenant-owned" no longer tells
  // buckets apart; what does is whether the owner granted it to others.
  it("labels buckets by whether their owner shared them", async () => {
    h.getPlatformStats.mockResolvedValue(response());
    render(<StatsPage />);
    expect(await screen.findByText("3 shared")).toBeInTheDocument();
    expect(
      screen.getByText(OWNER_ONLY_BUCKETS_LABEL).closest("div"),
    ).toHaveTextContent("2");
    expect(screen.queryByText(/tenant-owned/i)).not.toBeInTheDocument();
  });

  it("says the census is unavailable instead of rendering zeros", async () => {
    h.getPlatformStats.mockResolvedValue(
      response({
        rls: {
          $typeName: "paladin.admin.v1.RLSStats",
          available: false,
          objects: undefined,
          quotas: undefined,
          capabilities: undefined,
          apiTokens: undefined,
          subscriptions: undefined,
        },
      }),
    );
    render(<StatsPage />);

    // One flag, six censuses — the four worker-fed panels, the Objects
    // panel and the per-tenant table — degrade together.
    expect(await screen.findAllByText("unavailable")).toHaveLength(6);
    // The reason and the fix are said once, not in every card.
    expect(screen.getAllByText(/worker\.ops_url/)).toHaveLength(1);
    expect(screen.getAllByText(/Census unavailable — see above/)).toHaveLength(
      6,
    );
    // The inventory half still renders — a dead worker must not blank the page.
    expect(screen.getByText("1 in trash")).toBeInTheDocument();
    expect(screen.queryByRole("cell", { name: "All tenants" })).toBeNull();
  });

  it("renders the RLS'd censuses: quotas, capabilities, tokens, events", async () => {
    h.getPlatformStats.mockResolvedValue(response());
    render(<StatsPage />);

    await screen.findByText("1 in trash");

    // Quota cap proximity — the two numbers an operator acts on.
    expect(screen.getByText("Quotas at / over limit")).toBeInTheDocument();
    expect(screen.getByText("Quotas near limit (≥90%)")).toBeInTheDocument();
    // Capability + token expiry windows differ on purpose (24h vs 7d).
    expect(screen.getByText("Capabilities expiring < 24h")).toBeInTheDocument();
    expect(screen.getByText("M2M tokens expiring < 7d")).toBeInTheDocument();
    expect(screen.getByText("Never used")).toBeInTheDocument();
    // Subscription sink mix.
    expect(screen.getByText("With CEL filter")).toBeInTheDocument();
  });

  it("labels the enforced usage as lagging and states its coverage", async () => {
    h.getPlatformStats.mockResolvedValue(response());
    render(<StatsPage />);

    // Quotas are opt-in, so the page says how much of the fleet the
    // enforced number covers — without that, comparing it to the live
    // census means nothing.
    const covered = await screen.findByText("Tenants covered");
    expect(covered.closest("div")).toHaveTextContent("2 / 3");
    // Which of the two numbers wins when they disagree is a click away,
    // not a paragraph stretching the card.
    expect(screen.queryByText(/authoritative count/)).not.toBeInTheDocument();
    await userEvent.click(
      screen.getByRole("button", { name: "About enforced usage" }),
    );
    expect(
      await screen.findByText(/census is the authoritative count of what/),
    ).toBeInTheDocument();
  });

  it("says when the census was taken beside the refresh", async () => {
    h.getPlatformStats.mockResolvedValue(
      response({ collectedAt: { seconds: 1_792_000_000n, nanos: 0 } }),
    );
    render(<StatsPage />);
    expect(await screen.findByText(/^As of /)).toBeInTheDocument();
  });

  it("adds the diagnostics the census carries", async () => {
    h.getPlatformStats.mockResolvedValue(response());
    render(<StatsPage />);
    await screen.findByText("1 in trash");

    // The census reports buckets by backend; the page now shows it.
    const buckets = screen
      .getByRole("heading", { name: "Buckets" })
      .closest("[data-slot=card]") as HTMLElement;
    expect(within(buckets).getByText("By backend")).toBeInTheDocument();
    // Each credential and subscription panel opens on its total.
    for (const [title, total] of [
      ["Capabilities", "6"],
      ["M2M tokens", "4"],
      ["Event subscriptions", "3"],
    ]) {
      const card = screen
        .getByRole("heading", { name: title })
        .closest("[data-slot=card]") as HTMLElement;
      expect(within(card).getByText("Total").closest("div")).toHaveTextContent(
        total,
      );
    }
    // A ninth panel: the object census at a glance.
    const objects = screen
      .getByRole("heading", { name: "Objects" })
      .closest("[data-slot=card]") as HTMLElement;
    expect(within(objects).getByText("By state")).toBeInTheDocument();
    expect(
      within(objects).getByText("Tenants storing objects"),
    ).toBeInTheDocument();
  });

  it("links each flagged count to the list behind it", async () => {
    h.getPlatformStats.mockResolvedValue(response());
    render(<StatsPage />);
    for (const [name, href] of [
      [/Tenants with no default binding\s*1/, "/tenants?bucket=none"],
      [/Collections with no bucket\s*2/, "/collections?sort=bucket&dir=asc"],
      [/Backends disabled\s*1/, "/storage-backends?state=disabled"],
      ["1 in trash", "/trash"],
    ] as const) {
      expect(await screen.findByRole("link", { name })).toHaveAttribute(
        "href",
        href,
      );
    }
    // Said once there, and as clear when there is none.
    expect(screen.getByText(/^None: backends read-only/)).toBeInTheDocument();
    // Nothing lists these, so they raise no flag.
    expect(screen.getByText("Never used")).not.toHaveClass("text-warning");
  });

  it("opens a tenant and its collections from the table", async () => {
    h.getPlatformStats.mockResolvedValue(response());
    render(<StatsPage />);
    expect(
      await screen.findByRole("link", { name: "acme-prod" }),
    ).toHaveAttribute("href", "/tenants/acme-prod");
    expect(
      screen.getByRole("link", { name: "12: collections of acme-prod" }),
    ).toHaveAttribute("href", "/tenants/acme-prod/collections");
    expect(screen.getByText("Acme Production")).toHaveAttribute(
      "title",
      "Acme Production",
    );
  });

  it("folds a group of zeros to one line", async () => {
    const base = response();
    h.getPlatformStats.mockResolvedValue({
      ...base,
      buckets: { ...base.buckets, versioningEnabled: 0n },
    });
    render(<StatsPage />);
    expect(
      await screen.findByText(
        "None: versioning on, object lock on, replication on.",
      ),
    ).toBeInTheDocument();
  });

  it("says nothing of a census that answers", async () => {
    h.getPlatformStats.mockResolvedValue(response());
    render(<StatsPage />);
    await screen.findByText("1 in trash");
    expect(screen.queryByText("live")).toBeNull();
    expect(screen.queryByText("unavailable")).toBeNull();
  });

  it("says why a read failed and reads again on Retry", async () => {
    h.getPlatformStats.mockRejectedValue(new Error("admin is down"));
    render(<StatsPage />);
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("admin is down");
    h.getPlatformStats.mockResolvedValue(response());
    await userEvent.click(within(alert).getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("1 in trash")).toBeInTheDocument();
  });

  it("explains the terms that decide whether a count is bad", async () => {
    h.getPlatformStats.mockResolvedValue(response());
    render(<StatsPage />);
    for (const term of [
      "default binding",
      "unbound collection",
      "storage layout",
    ]) {
      expect(
        await screen.findByRole("button", { name: `What is ${term}?` }),
      ).toBeInTheDocument();
    }
    expect(
      screen.getAllByRole("button", { name: "What is quota?" }).length,
    ).toBeGreaterThan(0);
  });

  it("adds a column for an object state the frontend does not know yet", async () => {
    h.getPlatformStats.mockResolvedValue(
      response({
        rls: rlsStats({
          objects: {
            states: [state("ARCHIVED", 4n, 8n)],
            totalCount: 4n,
            totalBytes: 8n,
            tenants: [
              {
                $typeName: "paladin.admin.v1.TenantObjectStats",
                tenantId: "22222222-2222-2222-2222-222222222222",
                slug: "beta",
                displayName: "",
                states: [state("ARCHIVED", 4n, 8n)],
                totalCount: 4n,
                totalBytes: 8n,
              },
            ],
            tenantsTruncated: 0n,
          },
        }),
      }),
    );
    render(<StatsPage />);

    expect(
      await screen.findByRole("columnheader", { name: "archived" }),
    ).toBeInTheDocument();
  });

  it("pages the per-tenant table past the server's cap", async () => {
    const tenant = (id: string, slug: string, count: bigint) => ({
      $typeName: "paladin.admin.v1.TenantObjectStats",
      tenantId: id,
      slug,
      displayName: "",
      states: [state("AVAILABLE", count, 0n)],
      totalCount: count,
      totalBytes: 0n,
    });
    const page = (
      tenants: ReturnType<typeof tenant>[],
      truncated: bigint,
      next: string,
    ) =>
      response({
        rls: rlsStats({
          objects: {
            states: [state("AVAILABLE", 13n, 0n)],
            totalCount: 13n,
            totalBytes: 0n,
            tenants,
            tenantsTruncated: truncated,
            tenantsNextPageToken: next,
          },
        }),
      });
    const big = tenant("11111111-1111-1111-1111-111111111111", "big", 9n);
    const small = tenant("22222222-2222-2222-2222-222222222222", "small", 4n);
    h.getPlatformStats.mockImplementation(
      async (req: { tenantPage?: { pageToken: string } }) =>
        req.tenantPage?.pageToken === "p2"
          ? // A count that moved between requests repeats a row.
            page([big, small], 0n, "")
          : page([big], 1n, "p2"),
    );
    render(<StatsPage />);

    expect(await screen.findByText("big")).toBeInTheDocument();
    expect(screen.queryByText("small")).not.toBeInTheDocument();
    expect(
      screen.getByText(/1 smaller tenant\(s\) not shown/),
    ).toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Show more" }));

    expect(await screen.findByText("small")).toBeInTheDocument();
    expect(screen.getAllByText("big")).toHaveLength(1);
    expect(h.getPlatformStats).toHaveBeenLastCalledWith({
      tenantPage: { pageSize: 0, pageToken: "p2" },
    });
    expect(
      screen.queryByRole("button", { name: "Show more" }),
    ).not.toBeInTheDocument();
    expect(screen.queryByText(/not shown/)).not.toBeInTheDocument();
  });

  it("keeps the note but offers no page when the server sends no token", async () => {
    h.getPlatformStats.mockResolvedValue(
      response({
        rls: rlsStats({
          objects: {
            ...rlsStats().objects,
            tenantsTruncated: 3n,
            tenantsNextPageToken: "",
          },
        }),
      }),
    );
    render(<StatsPage />);

    expect(
      await screen.findByText(/3 smaller tenant\(s\) not shown/),
    ).toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Show more" }),
    ).not.toBeInTheDocument();
  });

  describe("drill-down behind a flagged count", () => {
    const signalPage = (overrides: Record<string, unknown> = {}) => ({
      $typeName: "paladin.admin.v1.ListPlatformStatsTenantsResponse",
      tenants: [
        {
          $typeName: "paladin.admin.v1.SignalTenant",
          tenantId: "11111111-1111-1111-1111-111111111111",
          slug: "acme-prod",
          displayName: "Acme Production",
          count: 1n,
        },
      ],
      page: { nextPageToken: "" },
      tenantsTruncated: 0n,
      unattributed: 0n,
      ...overrides,
    });

    it("lists whose quotas are at limit, linking to each tenant's quotas", async () => {
      h.getPlatformStats.mockResolvedValue(response());
      h.listPlatformStatsTenants.mockResolvedValue(
        signalPage({ unattributed: 2n }),
      );
      render(<StatsPage />);

      const trigger = await screen.findByRole("button", {
        name: "Quotas at / over limit: show tenants",
      });
      // Asked only when the operator asks, not on every poll.
      expect(h.listPlatformStatsTenants).not.toHaveBeenCalled();

      await userEvent.click(trigger);

      const link = await screen.findByRole("link", { name: /acme-prod/ });
      expect(link).toHaveAttribute("href", "/tenants/acme-prod/quotas");
      expect(h.listPlatformStatsTenants).toHaveBeenCalledWith(
        expect.objectContaining({
          signal: PlatformStatsSignal.QUOTA_AT_LIMIT,
        }),
      );
      expect(screen.getByText(`2 ${UNATTRIBUTED_SUFFIX}`)).toBeInTheDocument();
    });

    it("sends each signal to its own tenant tab", async () => {
      h.getPlatformStats.mockResolvedValue(response());
      h.listPlatformStatsTenants.mockResolvedValue(signalPage());
      render(<StatsPage />);

      await userEvent.click(
        await screen.findByRole("button", {
          name: "M2M tokens expiring < 7d: show tenants",
        }),
      );
      expect(
        await screen.findByRole("link", { name: /acme-prod/ }),
      ).toHaveAttribute("href", "/tenants/acme-prod/m2m-tokens");
      expect(h.listPlatformStatsTenants).toHaveBeenCalledWith(
        expect.objectContaining({
          signal: PlatformStatsSignal.API_TOKENS_EXPIRING,
        }),
      );
    });

    it("offers nothing to drill into at zero, or while the census is down", async () => {
      h.getPlatformStats.mockResolvedValue(
        response({
          rls: rlsStats({
            quotas: {
              total: 1n,
              tenantScoped: 1n,
              bucketScoped: 0n,
              withLimits: 1n,
              atLimit: 0n,
              nearLimit: 1n,
              usageObjectCount: 0n,
              usageTotalBytes: 0n,
            },
          }),
        }),
      );
      const { unmount } = render(<StatsPage />);
      await screen.findByRole("button", {
        name: "Quotas near limit (≥90%): show tenants",
      });
      expect(
        screen.queryByRole("button", {
          name: "Quotas at / over limit: show tenants",
        }),
      ).not.toBeInTheDocument();
      unmount();

      h.getPlatformStats.mockResolvedValue(
        response({ rls: rlsStats({ available: false }) }),
      );
      render(<StatsPage />);
      // The counts are still in the payload; only the flag says they are
      // not live.
      await screen.findAllByText("unavailable");
      expect(
        screen.queryByRole("button", { name: /show tenants/ }),
      ).not.toBeInTheDocument();
    });
  });
});
