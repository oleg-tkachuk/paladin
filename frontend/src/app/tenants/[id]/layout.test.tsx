import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen } from "@/test/utils";

const h = vi.hoisted(() => ({ resolve: vi.fn(), pathname: "/tenants/acme" }));

vi.mock("next/navigation", async (importOriginal) => ({
  ...(await importOriginal<typeof import("next/navigation")>()),
  notFound: vi.fn(),
  usePathname: () => h.pathname,
}));
vi.mock("@/lib/resources/tenant-resolve", () => ({
  useTenantResolve: h.resolve,
}));
vi.mock("@/components/layout/PageHeader", () => ({
  PageHeader: ({ title }: { title: string }) => <h1>{title}</h1>,
}));
vi.mock("@/components/layout/TenantTabs", () => ({
  TenantTabs: () => <div data-testid="tenant-tabs" />,
}));

import TenantLayout from "./layout";

function resolveTo(trashed: boolean) {
  h.resolve.mockReturnValue({
    tenant: {
      tenantId: "t-1",
      slug: "acme",
      displayName: "Acme",
      storageLayout: "shared",
      trashed,
    },
    loading: false,
    error: null,
    errorIsNotFound: false,
    retry: vi.fn(),
  });
}

beforeEach(() => {
  h.pathname = "/tenants/acme";
  h.resolve.mockReset();
});

describe("TenantLayout trash banner", () => {
  it("says a trashed tenant is frozen and links to the trash", () => {
    resolveTo(true);
    render(<TenantLayout>page</TenantLayout>);
    expect(screen.getByRole("status")).toHaveTextContent(
      "This tenant is in the trash.",
    );
    expect(
      screen.getByRole("link", { name: "Restore or purge it from the Trash" }),
    ).toHaveAttribute("href", "/trash");
  });

  it("shows no banner for a live tenant", () => {
    resolveTo(false);
    render(<TenantLayout>page</TenantLayout>);
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  });
});

// The tenant's name headed a collection's objects, and its tabs stood over the
// collection's own.
describe("TenantLayout header", () => {
  it("heads the workspace's pages", () => {
    resolveTo(false);
    render(<TenantLayout>page</TenantLayout>);
    expect(screen.getByRole("heading", { name: "Acme" })).toBeInTheDocument();
    expect(screen.getByTestId("tenant-tabs")).toBeInTheDocument();
  });

  it("leaves a collection's pages to the collection, trash banner kept", () => {
    h.pathname = "/tenants/acme/collections/docs/objects";
    resolveTo(true);
    render(<TenantLayout>page</TenantLayout>);
    expect(screen.queryByRole("heading")).not.toBeInTheDocument();
    expect(screen.queryByTestId("tenant-tabs")).not.toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveTextContent("in the trash");
  });
});

describe("TenantLayout notice", () => {
  it("shows the notice the tenant's labels carry", () => {
    h.resolve.mockReturnValue({
      tenant: {
        tenantId: "t-1",
        slug: "acme",
        displayName: "Acme",
        storageLayout: "shared",
        trashed: false,
        notice: {
          content: "Moving to the new backend on Friday",
          severity: "warning",
          permanent: true,
        },
      },
      loading: false,
      error: null,
      errorIsNotFound: false,
      retry: vi.fn(),
    });
    render(<TenantLayout>page</TenantLayout>);
    expect(screen.getByRole("status")).toHaveTextContent(
      "Warning: Moving to the new backend on Friday",
    );
  });
});
