import { create, fromJson } from "@bufbuild/protobuf";
import { anyPack, StructSchema } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { tenantsNearLimitsHref } from "@/lib/navigation/hrefs";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { render, screen, waitFor, within } from "@/test/utils";
import { ROLES } from "@/constants/roles";
import { ErrorInfoSchema } from "@/gen/google/rpc/error_details_pb";
import { MoneySchema } from "@/gen/google/type/money_pb";
import { OperationSchema } from "@/gen/paladin/admin/v1/operation_service_pb";
import {
  GetDispatcherStatsResponseSchema,
  GetPlatformStatsResponseSchema,
  PlatformStatsSignal,
} from "@/gen/paladin/admin/v1/system_service_pb";
import {
  TenantBudgetSchema,
  TenantBudgetSummarySchema,
} from "@/gen/paladin/admin/v1/tenant_budget_service_pb";
import { AuditLogEntrySchema } from "@/gen/paladin/admin/v1/types_pb";
import { OperationState } from "@/gen/paladin/common/v1/operation_pb";
import { PALADIN_ERROR_DOMAIN } from "@/hooks/errorContract";
import { ALL_CLEAR } from "@/lib/dashboard/checks";
import { BOOTSTRAP_TENANT_COUNT } from "@/lib/firstRun";
import type { HealthAll } from "@/lib/health";

const h = vi.hoisted(() => ({
  roles: [] as string[],
  version: null as null | { version: string; commit: string },
  operations: {} as {
    status: string;
    data: unknown[] | null;
    reason?: string;
  },
  health: {} as unknown,
  refreshShell: vi.fn(),
  // One date for every render, as the shell's state gives: a new one each time
  // makes the board report, and so render, for as long as a render takes a
  // millisecond, and the test never ends.
  lastUpdated: new Date("2026-01-01T00:00:00Z"),
  getHealth: vi.fn(),
  platformStats: vi.fn(),
  dispatcher: vi.fn(),
  signalTenants: vi.fn(),
  audit: vi.fn(),
  ops: vi.fn(),
  budgets: vi.fn(),
  tenants: vi.fn(),
  series: vi.fn(),
  getMine: vi.fn(),
  updateMine: vi.fn(),
}));
vi.mock("next/navigation", () => ({
  usePathname: () => "/",
  useRouter: () => ({ push: vi.fn() }),
  useSearchParams: () => new URLSearchParams(),
}));
vi.mock("@/components/layout/PageHeader", () => ({
  PageHeader: ({ actions }: { actions?: React.ReactNode }) => (
    <div>{actions}</div>
  ),
}));
vi.mock("@/components/features/audit/ActorName", () => ({
  ActorName: ({ subject }: { subject: string }) => subject,
}));
vi.mock("@/components/features/TenantName", () => ({
  TenantName: ({ tenantId }: { tenantId: string }) => tenantId,
}));
vi.mock("@/context/AuthContext", () => ({
  useAuth: () => ({
    user: { subject: "someone", roles: h.roles, tenantSlug: "acme" },
  }),
}));
vi.mock("@/context/ScopeContext", () => ({
  useScope: () => ({ tenant: { displayName: "Acme Corp" } }),
}));
vi.mock("@/context/StatsContext", () => ({
  useStats: () => ({ version: h.version }),
}));
vi.mock("@/context/ShellContext", () => ({
  useShell: () => ({
    operations: h.operations,
    lastUpdated: h.lastUpdated,
    refresh: h.refreshShell,
  }),
}));
vi.mock("@/lib/ui/build-info", async (orig) => ({
  ...(await orig<typeof import("@/lib/ui/build-info")>()),
  uiBuildInfo: () => ({ version: "1.2.0", commit: "abc1234", buildTime: "" }),
}));
vi.mock("@/lib/platformHealth", () => ({
  healthAllFromResponse: () => h.health,
}));
vi.mock("@/lib/connect/client", () => ({
  adminSystemClient: {
    getPlatformHealth: h.getHealth,
    getPlatformStats: h.platformStats,
    getDispatcherStats: h.dispatcher,
    listPlatformStatsTenants: h.signalTenants,
  },
  auditClient: { listAuditLog: h.audit },
  adminOperationClient: { listOperations: h.ops },
  tenantBudgetClient: { summarizeTenantBudgets: h.budgets },
  tenantClient: { listTenants: h.tenants },
  billingClient: { listTenantTimeSeries: h.series },
  userSettingsClient: { getMine: h.getMine, updateMine: h.updateMine },
}));

import { TREND_LABEL } from "@/components/dashboard/BudgetCard";

import DashboardPage from "./page";

const n = BigInt;
const role = (name: string, status = "healthy", message = "") => ({
  role: name,
  status,
  checked_at: "",
  components: [
    { name: "queue", category: "subsystem", status, message, latency_ms: 1 },
  ],
});
const healthOf = (...roles: ReturnType<typeof role>[]) =>
  ({ roles }) as unknown as HealthAll;

/** An installation past its first run. */
const stats = (quotas: { at?: number; near?: number; limits?: number } = {}) =>
  create(GetPlatformStatsResponseSchema, {
    backends: { total: 1n },
    tenants: { total: n(BOOTSTRAP_TENANT_COUNT + 1) },
    buckets: { total: 1n },
    collections: { total: 1n },
    rls: {
      available: true,
      objects: { totalCount: 1n },
      apiTokens: { total: 1n },
      quotas: {
        atLimit: n(quotas.at ?? 0),
        nearLimit: n(quotas.near ?? 0),
        withLimits: n(quotas.limits ?? 10),
      },
    },
  });
const usd = (units: number) =>
  create(MoneySchema, { currencyCode: "USD", units: n(units) });
const budget = (slug: string, spent: number, utilisationPct: number) =>
  create(TenantBudgetSummarySchema, {
    tenantId: `id-${slug}`,
    slug,
    displayName: slug,
    utilisationPct,
    budget: create(TenantBudgetSchema, {
      spent: usd(spent),
      budgetCeiling: { case: "maxBudget", value: usd(100) },
    }),
  });

/** The one card with this title; null when it is not on the page. */
const card = (title: string) =>
  screen
    .queryAllByText(title)
    .map((el) => el.closest<HTMLElement>('[data-slot="card"]'))
    .find((el) => el !== null) ?? null;
const cardOf = async (title: string) => {
  await waitFor(() => expect(card(title)).not.toBeNull());
  return within(card(title)!);
};
const spoken = () => screen.getByRole("status").textContent;

beforeEach(() => {
  h.roles = [ROLES.platformAdmin];
  h.version = null;
  h.operations = { status: "ok", data: [] };
  h.health = healthOf(role("api"), role("dispatcher"));
  h.refreshShell.mockReset().mockResolvedValue(undefined);
  h.getHealth.mockReset().mockResolvedValue({});
  h.platformStats.mockReset().mockResolvedValue(stats());
  h.dispatcher
    .mockReset()
    .mockResolvedValue(
      create(GetDispatcherStatsResponseSchema, { available: true }),
    );
  h.signalTenants.mockReset().mockResolvedValue({ tenants: [] });
  h.audit.mockReset().mockResolvedValue({ entries: [] });
  h.ops.mockReset().mockResolvedValue({ operations: [], page: {} });
  h.budgets.mockReset().mockResolvedValue({ summaries: [], page: {} });
  h.tenants.mockReset().mockResolvedValue({ tenants: [], page: {} });
  h.series.mockReset().mockResolvedValue({ series: [] });
  h.getMine.mockReset().mockResolvedValue({ preferences: {} });
  h.updateMine
    .mockReset()
    .mockImplementation(async (settings: object) => settings);
});

describe("the dashboard's status line", () => {
  it("says all clear once every check has answered, and names each", async () => {
    render(<DashboardPage />);
    expect(await screen.findAllByText(ALL_CLEAR)).not.toHaveLength(0);
    for (const name of [
      "Platform healthy",
      "No failed operations",
      "No tenant near its budget",
      "No quota near its limit",
      "No event deliveries behind",
      "No tenant past its retention",
      "Nothing of yours running",
    ]) {
      expect(screen.getByRole("link", { name })).toBeInTheDocument();
    }
    expect(screen.getByText(/^As of /)).toBeInTheDocument();
    expect(spoken()).toBe(ALL_CLEAR);
  });

  // It said "All clear" while the trash could not be read at all.
  it("says which check it could not make", async () => {
    h.tenants.mockRejectedValue(new ConnectError("down", Code.Unavailable));
    render(<DashboardPage />);
    expect(
      await screen.findByRole("link", { name: "Trash not checked" }),
    ).toBeInTheDocument();
    expect(screen.queryByText(ALL_CLEAR)).toBeNull();
    expect(spoken()).toBe("6 of 7 checks answered. Trash not checked");
    expect(
      (await cardOf("Trash")).getByRole("button", {
        name: "Retry Trash",
      }),
    ).toBeInTheDocument();
  });

  // The button did nothing one could see when the second read failed too.
  it("says a retry was made and changed nothing", async () => {
    h.tenants.mockRejectedValue(new ConnectError("down", Code.Unavailable));
    render(<DashboardPage />);
    const c = await cardOf("Trash");
    expect(c.getByText(/the admin role did not answer/)).toBeInTheDocument();
    const retry = c.getByRole("button", { name: "Retry Trash" });
    await userEvent.click(retry);
    expect(await c.findByText(/^Tried again at /)).toBeInTheDocument();
    expect(retry).toHaveFocus();
  });

  it("says one failure once, however many checks it took", async () => {
    const down = new ConnectError("refused", Code.Unavailable);
    for (const read of [h.tenants, h.ops, h.budgets, h.dispatcher]) {
      read.mockRejectedValue(down);
    }
    render(<DashboardPage />);
    const c = await cardOf("4 checks could not be read");
    expect(c.getAllByRole("button")).toHaveLength(1);
    expect(card("Trash")).toBeNull();
    expect(
      screen.getByRole("link", { name: "Trash not checked" }),
    ).toHaveAttribute("href", "#check-shared");
  });

  // One role's health was read as the platform's: a dead worker was "Healthy".
  it("takes every role's health, and names the component at fault", async () => {
    h.health = healthOf(
      role("api"),
      role("worker", "unhealthy", "no jobs run"),
    );
    render(<DashboardPage />);
    expect(
      await screen.findAllByText("Platform unhealthy: queue on worker"),
    ).not.toHaveLength(0);
    expect(screen.getByText(/no jobs run/)).toBeInTheDocument();
    expect(spoken()).toContain("queue on worker");
    expect(
      screen.getByRole("link", { name: "Platform unhealthy" }),
    ).toHaveAttribute("href", "/health");
  });

  it("asks every check again on Refresh", async () => {
    render(<DashboardPage />);
    await screen.findAllByText(ALL_CLEAR);
    await userEvent.click(screen.getByRole("button", { name: /refresh/i }));
    for (const read of [
      h.getHealth,
      h.platformStats,
      h.dispatcher,
      h.audit,
      h.ops,
      h.budgets,
      h.tenants,
    ]) {
      await waitFor(() => expect(read).toHaveBeenCalledTimes(2));
    }
    expect(h.refreshShell).toHaveBeenCalled();
  });
});

describe("who sees which checks", () => {
  it("asks a tenant admin only for what the role may read", async () => {
    h.roles = [ROLES.tenantAdmin];
    render(<DashboardPage />);
    expect(await screen.findAllByText(ALL_CLEAR)).not.toHaveLength(0);
    for (const read of [h.platformStats, h.dispatcher, h.budgets, h.tenants]) {
      expect(read).not.toHaveBeenCalled();
    }
    // Their failed operations are one tenant's, and it says whose.
    expect(
      screen.getByRole("link", { name: "No failed operations in Acme Corp" }),
    ).toHaveAttribute("href", "/operations?scope=tenant&failures=true");
    expect(h.ops).toHaveBeenCalledWith(
      expect.objectContaining({ allTenants: false }),
      expect.anything(),
    );
  });

  it("explains the missing role to a tenant.user instead", () => {
    h.roles = [ROLES.tenantUser];
    render(<DashboardPage />);
    expect(screen.getByText(/holds no admin role/)).toBeInTheDocument();
    expect(screen.getByText(ROLES.tenantUser)).toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: "My capabilities" }),
    ).toBeInTheDocument();
    expect(h.audit).not.toHaveBeenCalled();
    expect(screen.queryByRole("status")).toBeNull();
  });
});

describe("failed operations", () => {
  const failed = create(OperationSchema, {
    name: "tenants/t-9/operations/f-1",
    type: "BatchCopy",
    state: OperationState.FAILED,
    initiatorSubject: "alice",
    result: { case: "error", value: { code: 13, message: "bucket gone" } },
  });

  it("lists every tenant's for a platform admin, each a link to its record", async () => {
    h.ops.mockResolvedValue({
      operations: [failed],
      page: { nextPageToken: "more" },
    });
    render(<DashboardPage />);
    const c = await cardOf("Failed operations");
    expect(h.ops).toHaveBeenCalledWith(
      expect.objectContaining({ filter: "has_failures", allTenants: true }),
      expect.anything(),
    );
    expect(c.getByText("1+")).toBeInTheDocument();
    expect(c.getByText(/bucket gone/)).toBeInTheDocument();
    expect(c.getByText(/^in t-9$/)).toBeInTheDocument();
    expect(c.getByRole("link", { name: "Copy objects" })).toHaveAttribute(
      "href",
      "/operations?scope=all&failures=true&id=tenants%2Ft-9%2Foperations%2Ff-1",
    );
    // The way on opens the failures, not the reader's own operations.
    expect(c.getByRole("link", { name: "Open failures" })).toHaveAttribute(
      "href",
      "/operations?scope=all&failures=true",
    );
  });

  // A batch that ran to its end leaving objects behind is a failure too.
  it("counts a batch that left objects behind, and says what it left", async () => {
    h.ops.mockResolvedValue({
      operations: [
        create(OperationSchema, {
          name: "operations/p-1",
          type: "BatchDelete",
          state: OperationState.SUCCEEDED,
          failedCount: 1n,
          result: {
            case: "response",
            value: anyPack(
              StructSchema,
              fromJson(StructSchema, { total: 2, succeeded: 1, failed: 1 }),
            ),
          },
        }),
      ],
      page: {},
    });
    render(<DashboardPage />);
    const c = await cardOf("Failed operations");
    expect(c.getByText("Move to trash")).toBeInTheDocument();
    expect(c.getByText(/1 failed/)).toBeInTheDocument();
  });
});

describe("budget alerts", () => {
  it("says how far over a tenant is, and never 100% short of it", async () => {
    h.budgets.mockResolvedValue({
      summaries: [budget("over", 120, 100), budget("near", 99, 99.6)],
      page: { nextPageToken: "more" },
    });
    render(<DashboardPage />);
    const c = await cardOf("Budget alerts");
    expect(c.getByText(/^over by .*20/)).toBeInTheDocument();
    expect(c.getByText("99%")).toBeInTheDocument();
    expect(c.getByText("2+")).toBeInTheDocument();
    expect(c.getByRole("link", { name: /^Open tenants/ })).toHaveAttribute(
      "href",
      tenantsNearLimitsHref(),
    );
    expect(c.getByRole("link", { name: "over" })).toHaveAttribute(
      "href",
      "/tenants/over/budget",
    );
  });

  it("draws a spend trend only where there was spend", async () => {
    h.budgets.mockResolvedValue({
      summaries: [budget("busy", 92, 92), budget("idle", 92, 92)],
      page: {},
    });
    h.series.mockResolvedValue({
      series: [
        {
          tenantId: "id-busy",
          buckets: [
            {
              start: {
                seconds: n(Math.floor(Date.now() / 1000)) - 86_400n,
                nanos: 0,
              },
              chargeCount: 2n,
              spent: usd(3),
            },
          ],
        },
        { tenantId: "id-idle", buckets: [] },
      ],
    });
    render(<DashboardPage />);
    expect(
      await screen.findAllByRole("img", { name: TREND_LABEL }),
    ).toHaveLength(1);
    expect(h.series).toHaveBeenCalledTimes(1);
  });

  // Switched off is an answer: no budget to be near, and not a failed read.
  it("does not call capabilities switched off a failure", async () => {
    // As budgetDisabled answers it: the reason, not the code or the words.
    h.budgets.mockRejectedValue(
      new ConnectError("off", Code.Unavailable, undefined, [
        {
          desc: ErrorInfoSchema,
          value: {
            domain: PALADIN_ERROR_DOMAIN,
            reason: "ERROR_REASON_FEATURE_DISABLED",
          },
        },
      ]),
    );
    render(<DashboardPage />);
    expect(
      await screen.findByRole("link", {
        name: "No budgets: capabilities are off",
      }),
    ).toBeInTheDocument();
    expect(screen.getAllByText(ALL_CLEAR)).not.toHaveLength(0);
    expect(card("Budget alerts")).toBeNull();
  });
});

describe("quotas", () => {
  it("draws the split, and names the tenants at a limit first", async () => {
    h.signalTenants.mockImplementation(async ({ signal }) => ({
      tenants:
        signal === PlatformStatsSignal.QUOTA_AT_LIMIT
          ? [{ tenantId: "t-full" }]
          : [{ tenantId: "t-near" }, { tenantId: "t-full" }],
    }));
    h.platformStats.mockResolvedValue(stats({ at: 2, near: 3, limits: 10 }));
    render(<DashboardPage />);
    const c = await cardOf("Quotas");
    expect(
      c.getByRole("img", { name: "2 at limit · 3 near · 5 within" }),
    ).toBeInTheDocument();
    expect(await c.findByRole("link", { name: "t-full" })).toHaveAttribute(
      "href",
      "/tenants/t-full/quotas",
    );
    expect(c.getAllByRole("listitem").map((r) => r.textContent)).toEqual([
      "t-fullat its limit",
      "t-nearnear it",
    ]);
  });

  it("says no limits are set rather than none is near", async () => {
    h.platformStats.mockResolvedValue(stats({ limits: 0 }));
    render(<DashboardPage />);
    expect(
      await screen.findByRole("link", { name: "No quota limits set" }),
    ).toBeInTheDocument();
  });

  // A refusal is the role's, not an outage: Health would not explain it.
  it("says a refused read is the role's doing", async () => {
    h.platformStats.mockRejectedValue(
      new ConnectError("no", Code.PermissionDenied),
    );
    render(<DashboardPage />);
    const c = await cardOf("Quotas");
    expect(
      c.getByText("Your role does not allow this read."),
    ).toBeInTheDocument();
    expect(c.queryByRole("link", { name: "Health" })).toBeNull();
  });

  it("says why they are unknown", async () => {
    h.platformStats.mockRejectedValue(new Error("stats down"));
    render(<DashboardPage />);
    expect(
      (await cardOf("Quotas")).getByText(/stats down/),
    ).toBeInTheDocument();
  });
});

describe("event deliveries", () => {
  const dispatcher = (o: object) =>
    create(GetDispatcherStatsResponseSchema, { available: true, ...o });

  it("names the subscriptions held back, with where and why", async () => {
    h.dispatcher.mockResolvedValue(
      dispatcher({
        pending: 5n,
        failed: 2n,
        oldestPendingSeconds: 125n,
        subscriptions: [
          { subscriptionId: "sub-ok", tenantId: "t" },
          {
            subscriptionId: "sub-stuck",
            tenantId: "t-1",
            pending: 3n,
            failed: 2n,
            lastStatusCode: 502,
            lastError: "bad gateway",
          },
        ],
      }),
    );
    render(<DashboardPage />);
    const c = await cardOf("Event deliveries");
    expect(c.getByText("Failing")).toBeInTheDocument();
    expect(c.getByRole("link", { name: "sub-stuck" })).toHaveAttribute(
      "href",
      "/tenants/t-1/event-subscriptions",
    );
    expect(c.getByText("HTTP 502")).toBeInTheDocument();
    expect(c.getByText("bad gateway")).toBeInTheDocument();
    expect(c.queryByText("sub-ok")).toBeNull();
  });

  it("is quiet over a short queue", async () => {
    h.dispatcher.mockResolvedValue(
      dispatcher({ pending: 2n, oldestPendingSeconds: 3n }),
    );
    render(<DashboardPage />);
    await screen.findAllByText(ALL_CLEAR);
    expect(card("Event deliveries")).toBeNull();
  });

  it("tells a silent dispatcher from a deployment without one", async () => {
    h.dispatcher.mockResolvedValue(dispatcher({ available: false }));
    const { unmount } = render(<DashboardPage />);
    expect(
      (await cardOf("Event deliveries")).getByText(/did not answer/),
    ).toBeInTheDocument();
    unmount();

    h.health = healthOf(role("api"));
    render(<DashboardPage />);
    expect(
      await screen.findByRole("link", {
        name: "No event dispatcher runs here",
      }),
    ).toBeInTheDocument();
  });
});

describe("tenants past their retention", () => {
  it("says how many, and links to the trash", async () => {
    h.tenants.mockResolvedValue({
      tenants: [{ tenantId: "a" }],
      page: { nextPageToken: "next" },
    });
    render(<DashboardPage />);
    const c = await cardOf("Trash");
    expect(
      c.getByText(/1\+ tenants are in the trash past retention/),
    ).toBeInTheDocument();
    expect(c.getByRole("link", { name: "Review in Trash" })).toHaveAttribute(
      "href",
      "/trash",
    );
    expect(h.tenants).toHaveBeenCalledWith(
      expect.objectContaining({ onlyTrashed: true, filter: "purge_eligible" }),
      expect.anything(),
    );
  });
});

describe("recent activity", () => {
  it("shows a refusal as one, with its reason and a link to the entry", async () => {
    h.audit.mockResolvedValue({
      entries: [
        create(AuditLogEntrySchema, {
          entryId: "e-1",
          action: "/paladin.admin.v1.TenantService/PurgeTenant",
          resourceName: "tenants/acme",
          actorSubject: "alice",
          errorMessage: "permission_denied: not yours",
        }),
      ],
    });
    render(<DashboardPage />);
    expect(
      await screen.findByRole("link", { name: "Purge tenant refused" }),
    ).toHaveAttribute("href", "/audit?id=e-1");
    expect(screen.getByText("not yours")).toBeInTheDocument();
    expect(screen.getByText("acme")).toBeInTheDocument();
  });

  it("is no check: its failure leaves the verdict alone", async () => {
    h.audit.mockRejectedValue(new Error("audit down"));
    render(<DashboardPage />);
    expect(await screen.findAllByText(ALL_CLEAR)).not.toHaveLength(0);
    expect(
      (await cardOf("Recent activity")).getByText(/audit down/),
    ).toBeInTheDocument();
  });
});

describe("the reader's own operations", () => {
  const op = (id: string, state: OperationState) =>
    create(OperationSchema, { name: `operations/${id}`, state });

  it("lists the running ones only; failures have a card of their own", async () => {
    h.operations = {
      status: "ok",
      data: [
        op("run", OperationState.RUNNING),
        op("bad", OperationState.FAILED),
        op("ok", OperationState.SUCCEEDED),
      ],
    };
    render(<DashboardPage />);
    const c = await cardOf("My operations");
    expect(c.getAllByRole("listitem")).toHaveLength(1);
    expect(
      await screen.findByRole("link", { name: "1 of yours running" }),
    ).toBeInTheDocument();
  });

  it("says why when they cannot be read", async () => {
    h.operations = { status: "unavailable", data: null, reason: "plane down" };
    render(<DashboardPage />);
    expect(
      (await cardOf("My operations")).getByText(/plane down/),
    ).toBeInTheDocument();
  });
});

describe("the first steps", () => {
  const fresh = () => {
    const s = stats();
    s.buckets!.total = 0n;
    return s;
  };

  it("leads to what is left, saying in words what is done", async () => {
    h.platformStats.mockResolvedValue(fresh());
    render(<DashboardPage />);
    expect(
      await screen.findByText("Getting started: 5 of 6 done"),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: /Create a bucket/ }),
    ).toHaveAttribute("href", "/buckets");
    expect(screen.getAllByText("(done)")).toHaveLength(5);
  });

  it("is hidden for good, as the reader's preference", async () => {
    h.platformStats.mockResolvedValue(fresh());
    render(<DashboardPage />, { preferences: {} });
    await userEvent.click(await screen.findByRole("button", { name: "Hide" }));
    await waitFor(() => expect(screen.queryByTestId("first-run")).toBeNull());
    await waitFor(() =>
      expect(h.updateMine).toHaveBeenCalledWith(
        expect.objectContaining({
          preferences: expect.objectContaining({
            "console.hideFirstRun": true,
          }),
        }),
      ),
    );
  });

  // It vanished as if saved, and was back on the next visit.
  it("comes back, with the reason, when hiding it was not saved", async () => {
    h.platformStats.mockResolvedValue(fresh());
    h.updateMine.mockRejectedValue(new Error("settings down"));
    render(<DashboardPage />, { preferences: {} });
    await userEvent.click(await screen.findByRole("button", { name: "Hide" }));
    await waitFor(() => expect(h.updateMine).toHaveBeenCalled());
    expect(await screen.findByTestId("first-run")).toBeInTheDocument();
  });

  it("stays hidden once the reader hid it", async () => {
    const preferences = { "console.hideFirstRun": true };
    h.platformStats.mockResolvedValue(fresh());
    h.getMine.mockResolvedValue({ preferences });
    render(<DashboardPage />, { preferences });
    await screen.findAllByText(ALL_CLEAR);
    expect(screen.queryByTestId("first-run")).toBeNull();
  });
});

describe("the build", () => {
  it("is not mentioned when the console and the backend match", async () => {
    h.version = { version: "1.2.0", commit: "abc1234ffff" };
    render(<DashboardPage />);
    await screen.findAllByText(ALL_CLEAR);
    expect(screen.queryByText(/different commits/)).toBeNull();
  });

  it("is, when they were built from different commits", () => {
    h.version = { version: "1.3.0", commit: "def5678" };
    render(<DashboardPage />);
    expect(
      screen.getByRole("link", { name: /built from different commits/ }),
    ).toHaveAttribute("href", "/health");
  });
});
