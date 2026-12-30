import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, within } from "@testing-library/react";

const h = vi.hoisted(() => ({ pathname: "/tenants/acme" }));
vi.mock("next/navigation", () => ({ usePathname: () => h.pathname }));

import { TenantTabs } from "./TenantTabs";

const groups = () => screen.getByRole("tablist", { name: "Workspace" });

describe("TenantTabs", () => {
  beforeEach(() => {
    h.pathname = "/tenants/acme";
  });

  it("shows the groups, not every page, in the first row", () => {
    render(<TenantTabs tenantId="acme" />);
    expect(
      within(groups())
        .getAllByRole("tab")
        .map((t) => t.textContent),
    ).toEqual([
      "Overview of acme",
      "Collections of acme",
      "Storage of acme",
      "Access of acme",
      "Activity of acme",
      "Limits of acme",
    ]);
  });

  it("opens a group on its first page", () => {
    render(<TenantTabs tenantId="acme" />);
    expect(
      within(groups()).getByRole("tab", { name: "Access of acme" }),
    ).toHaveAttribute("href", "/tenants/acme/policies");
  });

  // A page of a group lights the group and itself in the second row.
  it("marks the group and the page a URL is on", () => {
    h.pathname = "/tenants/acme/m2m-tokens";
    render(<TenantTabs tenantId="acme" />);
    expect(
      within(groups()).getByRole("tab", { name: "Access of acme" }),
    ).toHaveAttribute("aria-selected", "true");
    const pages = screen.getByRole("tablist", { name: "Access" });
    expect(
      within(pages).getByRole("tab", { name: "M2M tokens of acme" }),
    ).toHaveAttribute("aria-selected", "true");
    expect(
      within(pages).getByRole("tab", { name: "Policies of acme" }),
    ).toHaveAttribute("aria-selected", "false");
  });

  // On a phone the row is wider than the screen.
  it("scrolls its row to the current tab", () => {
    h.pathname = "/tenants/acme/budget";
    const left = vi
      .spyOn(HTMLElement.prototype, "offsetLeft", "get")
      .mockReturnValue(400);
    render(<TenantTabs tenantId="acme" />);
    expect(groups().scrollLeft).toBe(400);
    left.mockRestore();
  });

  it("shows no second row for a group of one page", () => {
    h.pathname = "/tenants/acme/collections/docs";
    render(<TenantTabs tenantId="acme" />);
    expect(screen.getAllByRole("tablist")).toHaveLength(1);
  });
});
