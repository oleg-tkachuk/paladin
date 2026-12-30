import { beforeEach, describe, expect, it, vi } from "vitest";

import { render, screen, waitFor } from "@/test/utils";
import { shortTenantId } from "@/lib/tenant/sessionTenantLabel";

const h = vi.hoisted(() => ({ getTenant: vi.fn() }));
vi.mock("@/lib/connect/client", () => ({
  tenantClient: { getTenant: h.getTenant },
}));

import { TenantName } from "./TenantName";

const ID = "0199d3a0-0000-7000-8000-000000000001";

// In braces: a function a hook returns is run as its cleanup.
beforeEach(() => {
  h.getTenant.mockReset();
});

describe("TenantName", () => {
  it("names the tenant, its whole id in the tooltip", async () => {
    h.getTenant.mockResolvedValue({ displayName: "Acme Corp", slug: "acme" });
    render(<TenantName tenantId={ID} />);
    expect(await screen.findByText("Acme Corp")).toHaveAttribute("title", ID);
    expect(h.getTenant).toHaveBeenCalledWith(
      { name: `tenants/${ID}` },
      expect.anything(),
    );
  });

  it("keeps the short id when the name cannot be read", async () => {
    h.getTenant.mockRejectedValue(new Error("down"));
    render(<TenantName tenantId={ID} />);
    await waitFor(() => expect(h.getTenant).toHaveBeenCalled());
    expect(screen.getByText(shortTenantId(ID))).toBeInTheDocument();
  });
});
