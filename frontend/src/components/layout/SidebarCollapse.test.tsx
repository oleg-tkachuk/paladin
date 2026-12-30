import { beforeEach, describe, expect, it, vi } from "vitest";
import { createRef } from "react";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

// The pinned and recent resources are tested with their hook.
vi.mock("@/hooks/useResourceLinks", () => ({
  useResourceLinks: () => ({
    pinned: [],
    recent: [],
    visit: () => {},
    togglePin: async () => {},
    isPinned: () => false,
  }),
}));
const nav = vi.hoisted(() => ({ path: "/" }));
vi.mock("next/navigation", async (importOriginal) => ({
  ...(await importOriginal<typeof import("next/navigation")>()),
  usePathname: () => nav.path,
  useRouter: () => ({ push: vi.fn() }),
}));
const TENANT_ID = "01a0f4a9-7600-77a9-862e-11ea31d523ca";
const TENANT_NAME = "Platform";
vi.mock("@/context/AuthContext", () => ({
  useAuth: () => ({
    user: { subject: "admin", roles: ["platform.admin"], tenantId: TENANT_ID },
    logout: vi.fn(),
  }),
}));
vi.mock("@/context/ScopeContext", () => ({
  useScope: () => ({ tenant: { displayName: TENANT_NAME } }),
}));
const acting = vi.hoisted(() => ({
  tenant: null as {
    tenantId: string;
    slug: string;
    displayName: string;
  } | null,
}));
vi.mock("@/hooks/useActingTenant", () => ({
  useActingTenant: () => acting.tenant,
}));
vi.mock("@/components/layout/BuildVersion", () => ({
  BuildVersion: () => null,
}));

import { TooltipProvider } from "@/components/ui/Tooltip";
import { ACCOUNT_GROUP, SESSION_TENANT_GROUP, Sidebar } from "./Sidebar";
import { SIDEBAR_COLLAPSED_ATTR } from "./sidebarWidth";

// A bar fixed to the viewport clears the sidebar by reading this attribute
// (sidebarWidth.CLEAR_SIDEBAR); without it the bar would sit under a
// collapsed sidebar's freed space instead of centring on the content.
describe("Sidebar collapse", () => {
  it("marks itself collapsed, and unmarks itself when expanded", async () => {
    const { container } = render(
      <TooltipProvider>
        <Sidebar isOpen={false} onClose={vi.fn()} />
      </TooltipProvider>,
    );
    const aside = container.querySelector("aside")!;
    expect(aside).not.toHaveAttribute(SIDEBAR_COLLAPSED_ATTR);

    await userEvent.click(
      screen.getByRole("button", { name: "Collapse sidebar" }),
    );
    expect(aside).toHaveAttribute(SIDEBAR_COLLAPSED_ATTR);

    await userEvent.click(
      screen.getByRole("button", { name: "Expand sidebar" }),
    );
    expect(aside).not.toHaveAttribute(SIDEBAR_COLLAPSED_ATTR);
  });

  it("stays collapsed when the page is loaded again", async () => {
    const shown = () =>
      render(
        <TooltipProvider>
          <Sidebar isOpen={false} onClose={vi.fn()} />
        </TooltipProvider>,
      );
    const first = shown();
    await userEvent.click(
      screen.getByRole("button", { name: "Collapse sidebar" }),
    );
    first.unmount();

    const again = shown();
    expect(again.container.querySelector("aside")).toHaveAttribute(
      SIDEBAR_COLLAPSED_ATTR,
    );
    await userEvent.click(
      screen.getByRole("button", { name: "Expand sidebar" }),
    );
  });

  // The group's heading is the short label every group has; the tenant is
  // named on its own line, cut to the sidebar's width, its id on hover.
  it("names the session tenant under its group's heading", async () => {
    render(
      <TooltipProvider>
        <Sidebar isOpen={false} onClose={vi.fn()} />
      </TooltipProvider>,
    );
    await userEvent.click(
      screen.getByRole("button", { name: SESSION_TENANT_GROUP }),
    );
    const name = screen.getByTestId("session-tenant-name");
    expect(name).toHaveTextContent(TENANT_NAME);
    expect(name).toHaveAttribute("title", TENANT_ID);
    expect(name).toHaveClass("truncate");
  });
});

// Twenty-eight rows ran past the fold; the groups an operator seldom opens
// start closed, and each reader's choice is kept.
describe("Sidebar groups", () => {
  const shown = () =>
    render(
      <TooltipProvider>
        <Sidebar isOpen={false} onClose={vi.fn()} />
      </TooltipProvider>,
    );
  beforeEach(() => {
    localStorage.clear();
    nav.path = "/";
  });

  it("opens the platform's groups and closes the rest", () => {
    shown();
    expect(screen.getByRole("link", { name: "Tenants" })).toBeInTheDocument();
    expect(
      screen.getByRole("link", { name: "Health Status" }),
    ).toBeInTheDocument();
    for (const name of ["MCP", ACCOUNT_GROUP, SESSION_TENANT_GROUP]) {
      expect(screen.getByRole("button", { name })).toHaveAttribute(
        "aria-expanded",
        "false",
      );
    }
    expect(screen.queryByRole("link", { name: "Tools" })).toBeNull();
  });

  it("remembers a group opened or closed", async () => {
    const first = shown();
    await userEvent.click(screen.getByRole("button", { name: "MCP" }));
    await userEvent.click(screen.getByRole("button", { name: "System" }));
    first.unmount();
    shown();
    expect(screen.getByRole("link", { name: "Tools" })).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Billing" })).toBeNull();
  });

  // Closing the phone's drawer left focus at the top of the page.
  it("hands focus back to the menu button when the drawer closes", async () => {
    const menuButton = createRef<HTMLButtonElement>();
    const drawer = (isOpen: boolean) => (
      <TooltipProvider>
        <button ref={menuButton}>menu</button>
        <Sidebar isOpen={isOpen} onClose={vi.fn()} menuButton={menuButton} />
      </TooltipProvider>
    );
    const { rerender } = render(drawer(true));
    expect(
      screen.getByRole("navigation", { name: "Main" }),
    ).toBeInTheDocument();
    rerender(drawer(false));
    await waitFor(() => expect(menuButton.current).toHaveFocus());
  });

  it("keeps the page on screen in a closed group", () => {
    nav.path = "/mcp/tools";
    shown();
    expect(screen.getByRole("link", { name: "Tools" })).toHaveAttribute(
      "aria-current",
      "page",
    );
    expect(screen.queryByRole("link", { name: "Connect" })).toBeNull();
  });

  it("shows every row on the icon rail, which has no headings", async () => {
    shown();
    await userEvent.click(
      screen.getByRole("button", { name: "Collapse sidebar" }),
    );
    expect(document.querySelector('a[href="/mcp/tools"]')).not.toBeNull();
  });
});

// The g-jump that lands on a row is named beside it, from the same table the
// handler serves (lib/navShortcuts), so the hint cannot name another place.
describe("Sidebar shortcut hints", () => {
  beforeEach(() => localStorage.clear());
  const caps = (name: string) =>
    [...screen.getByRole("link", { name }).querySelectorAll("kbd")].map(
      (k) => k.textContent,
    );

  it("names a row's jump beside it, and none where no jump lands", () => {
    acting.tenant = null;
    render(
      <TooltipProvider>
        <Sidebar isOpen={false} onClose={vi.fn()} />
      </TooltipProvider>,
    );
    expect(caps("Audit Logs")).toEqual(["G", "A"]);
    expect(caps("Users")).toEqual(["G", "U"]);
    expect(caps("Upload")).toEqual([]);
  });

  // With a tenant on screen, g b goes to its buckets, not to the list of all.
  it("names no jump on a row the scoped jump passes by", () => {
    acting.tenant = { tenantId: TENANT_ID, slug: "acme", displayName: "Acme" };
    render(
      <TooltipProvider>
        <Sidebar isOpen={false} onClose={vi.fn()} />
      </TooltipProvider>,
    );
    expect(caps("Buckets")).toEqual([]);
    expect(caps("Audit Logs")).toEqual(["G", "A"]);
    acting.tenant = null;
  });
});
