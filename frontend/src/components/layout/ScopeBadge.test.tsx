import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";

const h = vi.hoisted(() => ({
  pathname: "/",
  roles: [] as string[],
  tenant: null as null | {
    tenantId: string;
    slug: string;
    displayName: string;
  },
}));
vi.mock("next/navigation", () => ({ usePathname: () => h.pathname }));
vi.mock("@/context/AuthContext", () => ({
  useAuth: () => ({ user: { roles: h.roles, tenantSlug: "acme" } }),
}));
vi.mock("@/context/ScopeContext", () => ({
  useScope: () => ({ tenant: { displayName: "Acme Corp" } }),
}));
vi.mock("@/app/tenants/[id]/tenant-context", () => ({
  useTenantOptional: () => h.tenant,
}));

import { ROLES } from "@/constants/roles";

import { ScopeBadge } from "./ScopeBadge";

describe("ScopeBadge", () => {
  beforeEach(() => {
    h.tenant = null;
    h.roles = [ROLES.platformAdmin];
  });

  it("says All tenants on a platform page", () => {
    h.pathname = "/storage-backends/primary/buckets/b1";
    render(<ScopeBadge />);
    expect(screen.getByText("All tenants")).toBeTruthy();
  });

  it("does not claim every tenant to a tenant admin", () => {
    h.pathname = "/";
    h.roles = [ROLES.tenantAdmin];
    render(<ScopeBadge />);
    expect(screen.queryByText("All tenants")).toBeNull();
    // It says whose the dashboard is instead.
    expect(screen.getByText("Acme Corp")).toBeInTheDocument();
  });

  it.each(["/profile", "/applications", "/my-capabilities"])(
    "says %s covers one account, to a platform admin too",
    (path) => {
      h.pathname = path;
      render(<ScopeBadge />);
      expect(screen.getByText("Your account")).toBeInTheDocument();
      expect(screen.queryByText("All tenants")).toBeNull();
    },
  );

  it("names the tenant a workspace page acts on", () => {
    h.pathname = "/tenants/acme/collections";
    h.tenant = { tenantId: "t-1", slug: "acme", displayName: "Acme Corp" };
    render(<ScopeBadge />);
    expect(screen.getByText("Acme Corp")).toBeTruthy();
    expect(screen.queryByText("All tenants")).toBeNull();
  });

  // Before the workspace resolves its tenant, the route still says which.
  it("falls back to the tenant the route names", () => {
    h.pathname = "/tenants/acme";
    render(<ScopeBadge />);
    expect(screen.getByText("acme")).toBeTruthy();
  });
});
