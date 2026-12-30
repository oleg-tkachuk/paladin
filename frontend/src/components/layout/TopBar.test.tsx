import { createRef } from "react";
import { describe, expect, it, vi } from "vitest";

import { act } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

import { render, screen } from "@/test/utils";
import { ROLES } from "@/constants/roles";
import { holdLeaving, type LeaveHolder } from "@/lib/navigation/leaveHold";

const h = vi.hoisted(() => ({ roles: [] as string[], logout: vi.fn() }));
vi.mock("next/navigation", () => ({ useRouter: () => ({ push: vi.fn() }) }));
vi.mock("@/context/AuthContext", () => ({
  useAuth: () => ({ user: { roles: h.roles }, logout: h.logout }),
}));
vi.mock("@/components/layout/ResourceLinks", () => ({ PinToggle: () => null }));
vi.mock("@/components/layout/TenantSwitcher", () => ({
  TenantSwitcher: () => null,
}));
vi.mock("@/components/features/RealTimeStatus", () => ({
  RealTimeStatus: () => null,
}));
vi.mock("@/components/BackgroundOpsDrawer", () => ({
  BackgroundOpsDrawer: () => <p>drawer</p>,
}));

import { TopBar } from "./TopBar";

const bar = () => <TopBar onMenuToggle={vi.fn()} menuButton={createRef()} />;

describe("TopBar", () => {
  // The list behind it is the admin plane's: without the role the button only
  // ever opened a refusal.
  it("offers the operations drawer to those who may read it", () => {
    h.roles = [ROLES.tenantAdmin];
    const { unmount } = render(bar());
    expect(screen.getByText("drawer")).toBeInTheDocument();
    unmount();
    h.roles = [ROLES.tenantUser];
    render(bar());
    expect(screen.queryByText("drawer")).toBeNull();
  });

  it("lets a page with something unsaved ask before signing out", async () => {
    const holder = vi.fn<LeaveHolder>();
    const release = holdLeaving(holder);
    render(bar());
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "Open user menu" }));
    await user.click(
      await screen.findByRole("menuitem", { name: /sign out/i }),
    );
    expect(h.logout).not.toHaveBeenCalled();
    act(() => holder.mock.calls[0][0]());
    expect(h.logout).toHaveBeenCalledOnce();
    release();
  });
});
