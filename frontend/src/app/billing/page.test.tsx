import { beforeEach, describe, expect, it, vi } from "vitest";
import userEvent from "@testing-library/user-event";
import { render, screen, waitFor, within } from "@/test/utils";

const h = vi.hoisted(() => ({
  spend: vi.fn(),
  series: vi.fn(),
  roles: [] as string[],
  scope: "t-1" as string | undefined,
}));
vi.mock("@/lib/connect/client", () => ({
  billingClient: {
    listTenantSpend: h.spend,
    getPlatformTimeSeries: h.series,
    getBillingSettings: () => Promise.resolve({ currencyCode: "USD" }),
  },
}));
vi.mock("@/context/AuthContext", () => ({
  useAuth: () => ({ user: { roles: h.roles } }),
}));
vi.mock("@/context/ScopeContext", () => ({
  useScope: () => ({ tenantId: h.scope }),
}));
vi.mock("@/components/layout/PageHeader", () => ({
  PageHeader: ({ title }: { title?: React.ReactNode }) => <h1>{title}</h1>,
}));
vi.mock("next/navigation", async () => {
  const r = await import("@/test/urlRouter");
  return {
    useRouter: () => ({ replace: r.urlRouter.replace }),
    useSearchParams: r.useTestSearchParams,
    usePathname: r.useTestPathname,
  };
});

import { urlRouter } from "@/test/urlRouter";
import { moneyFromNanos } from "@/lib/format/money";
import BillingPage from "./page";

const usd = (nanos: bigint) => moneyFromNanos(nanos, "USD");
const spendRows = {
  truncated: false,
  tenants: [
    {
      tenantId: "t-2",
      slug: "globex",
      displayName: "Globex",
      deleted: false,
      spent: usd(2_500_000_000n),
      refunded: usd(500_000_000n),
      chargeCount: 3n,
    },
    {
      tenantId: "t-3",
      slug: "smoke",
      displayName: "Smoke",
      deleted: true,
      spent: usd(400_000_000n),
      chargeCount: 1n,
    },
  ],
};

describe("BillingPage", () => {
  beforeEach(() => {
    h.spend.mockReset();
    h.spend.mockResolvedValue(spendRows);
    h.series.mockReset().mockResolvedValue({ buckets: [] });
    h.roles = [];
    h.scope = "t-1";
    urlRouter.reset("/billing");
  });

  describe("for a platform admin", () => {
    beforeEach(() => {
      h.roles = ["platform.admin"];
    });

    it("lists every tenant's spend, the server's order kept", async () => {
      render(<BillingPage />);
      await screen.findByRole("link", { name: "Globex" });
      const card = screen
        .getByText("Tenants by spend")
        .closest("[data-slot=card]") as HTMLElement;
      expect(
        within(card)
          .getAllByRole("link")
          .map((a) => a.textContent),
      ).toEqual(["Globex", "Smoke · in trash"]);
    });

    // A tenant's refunds under its spend; a tenant with none shows no note.
    it("says under a tenant's spend what was refunded from it", async () => {
      render(<BillingPage />);
      const globex = (
        await screen.findByRole("link", { name: "Globex" })
      ).closest("tr") as HTMLElement;
      expect(within(globex).getByText(/0\.5000 refunded$/)).toBeInTheDocument();
      const smoke = screen
        .getByRole("link", { name: "Smoke · in trash" })
        .closest("tr") as HTMLElement;
      expect(within(smoke).queryByText(/refunded/)).not.toBeInTheDocument();
    });

    // What the platform was charged in all, and each tenant's part of it.
    it("heads the page with the platform's totals, and each tenant's share", async () => {
      render(<BillingPage />);
      const spend = await screen.findByRole("group", { name: "Spend" });
      expect(spend).toHaveTextContent("2.9000");
      expect(screen.getByRole("group", { name: "Charges" })).toHaveTextContent(
        "4",
      );
      expect(screen.getByRole("group", { name: "Tenants" })).toHaveTextContent(
        "2",
      );
      const shares = screen
        .getAllByRole("progressbar", { name: "Share of the platform's spend" })
        .map((b) => b.getAttribute("aria-valuenow"));
      // 2.5 and 0.4 of 2.9.
      expect(shares).toEqual(["86", "14"]);
    });

    it("charts the platform's spend over the period, a day a bar", async () => {
      render(<BillingPage />);
      await waitFor(() => expect(h.series).toHaveBeenCalled());
      expect(h.series.mock.calls[0][0]).toMatchObject({ granularity: "day" });
      expect(
        await screen.findByText("Nothing was charged in this period."),
      ).toBeInTheDocument();
    });

    // A series that could not be read says so, rather than load for ever.
    it("says the spend over time could not be read", async () => {
      h.series.mockRejectedValue(new Error("unavailable"));
      render(<BillingPage />);
      expect(
        await screen.findByText(/Spend over time could not be loaded/),
      ).toBeInTheDocument();
    });

    it("links a row to that tenant's billing tab, with the period", async () => {
      urlRouter.reset("/billing", "period=7d");
      render(<BillingPage />);
      expect(
        await screen.findByRole("link", { name: "Globex" }),
      ).toHaveAttribute("href", "/tenants/globex/billing?period=7d");
    });

    it("says when no tenant spent anything", async () => {
      h.spend.mockResolvedValue({ truncated: false, tenants: [] });
      render(<BillingPage />);
      expect(
        await screen.findByText("No tenant spent anything in this period."),
      ).toBeInTheDocument();
    });

    // Both dates start empty in the address, which crashed the page.
    it("draws a custom period with no dates, and reads nothing", async () => {
      urlRouter.reset("/billing", "period=custom");
      render(<BillingPage />);
      expect(await screen.findByText("Choose both dates.")).toBeInTheDocument();
      expect(screen.getByRole("group", { name: "Spend" })).toHaveTextContent(
        "choose a period",
      );
      expect(h.spend).not.toHaveBeenCalled();
    });

    it("starts a custom period from the dates just shown", async () => {
      urlRouter.reset("/billing", "period=7d");
      render(<BillingPage />);
      await screen.findByRole("link", { name: "Globex" });
      await userEvent.click(screen.getByRole("button", { name: "Custom" }));
      const params = new URLSearchParams(urlRouter.search);
      expect(params.get("from")).toMatch(/^\d{4}-\d{2}-\d{2}$/);
      expect(params.get("to")).toMatch(/^\d{4}-\d{2}-\d{2}$/);
      expect(
        await screen.findByRole("link", { name: "Globex" }),
      ).toBeInTheDocument();
    });

    it("says in the tiles that the spend could not be read", async () => {
      h.spend.mockRejectedValue(new Error("unavailable"));
      render(<BillingPage />);
      await screen.findByText(/Tenants by spend could not be loaded/);
      expect(screen.getByRole("group", { name: "Spend" })).toHaveTextContent(
        "could not be read",
      );
    });

    it("does not call a cut list every tenant's spend", async () => {
      h.spend.mockResolvedValue({ ...spendRows, truncated: true });
      render(<BillingPage />);
      const spend = await screen.findByRole("group", { name: "Spend" });
      expect(spend).toHaveTextContent("of the tenants that spent most");
      expect(spend).not.toHaveTextContent("every tenant");
    });

    it("takes an old ?tenant= link to that tenant's tab", async () => {
      urlRouter.reset("/billing", "tenant=t-2&period=90d");
      render(<BillingPage />);
      await waitFor(() =>
        expect(urlRouter.pathname).toBe("/tenants/t-2/billing"),
      );
      expect(urlRouter.search).toBe("period=90d");
    });
  });

  it("takes anyone else to their own tenant's billing tab", async () => {
    render(<BillingPage />);
    await waitFor(() =>
      expect(urlRouter.pathname).toBe("/tenants/t-1/billing"),
    );
    expect(h.spend).not.toHaveBeenCalled();
  });

  it("says so when there is no tenant to show", async () => {
    h.scope = undefined;
    render(<BillingPage />);
    expect(await screen.findByText("No tenant to show")).toBeInTheDocument();
  });
});
