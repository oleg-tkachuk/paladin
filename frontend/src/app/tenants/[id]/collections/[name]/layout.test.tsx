import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen } from "@/test/utils";

const h = vi.hoisted(() => ({ pathname: "" }));

vi.mock("@/context/AuthContext", () => ({
  useAuth: () => ({ user: null }),
}));
vi.mock("@/context/ScopeContext", () => ({
  useScope: () => ({ tenant: null }),
}));
vi.mock("next/navigation", () => ({
  notFound: vi.fn(),
  usePathname: () => h.pathname,
  useRouter: () => ({ replace: vi.fn() }),
  useSearchParams: () => new URLSearchParams(),
}));
vi.mock("../../tenant-context", () => ({
  useTenantOptional: () => null,
  useTenant: () => ({ tenantId: "t-1", slug: "acme", displayName: "Acme" }),
}));
vi.mock("@/lib/navigation/routeParams", () => ({
  useRouteParams: () => ({ id: "acme", name: "docs" }),
}));
vi.mock("@/lib/queries/details", () => ({
  collectionDetailQuery: () => ({
    queryKey: ["collection", "docs"],
    queryFn: () => ({ tenantId: "t-1", displayName: "" }),
  }),
}));

import CollectionLayout from "./ClientLayout";

beforeEach(() => {
  h.pathname = "/tenants/acme/collections/docs/objects";
});

describe("CollectionLayout", () => {
  it("heads the collection's pages with its name and tabs", async () => {
    render(<CollectionLayout>the page</CollectionLayout>);
    expect(await screen.findByText("the page")).toBeInTheDocument();
    expect(
      screen.getByRole("heading", { level: 1, name: "docs" }),
    ).toBeInTheDocument();
    expect(screen.getByText("Collection of Acme")).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Objects" })).toBeInTheDocument();
  });

  it("leaves an object's page to name the object", async () => {
    h.pathname += "/report.pdf";
    render(<CollectionLayout>the object</CollectionLayout>);
    expect(await screen.findByText("the object")).toBeInTheDocument();
    expect(screen.queryByRole("heading")).not.toBeInTheDocument();
    expect(screen.queryByRole("tab")).not.toBeInTheDocument();
  });
});
