import { describe, expect, it, vi } from "vitest";

import { render, screen } from "@/test/utils";

vi.mock("next/navigation", async (original) => ({
  ...(await original<typeof import("next/navigation")>()),
  usePathname: () => "/my-capabilities",
  useSearchParams: () => new URLSearchParams(),
}));
vi.mock("@/context/AuthContext", () => ({ useAuth: () => ({ user: null }) }));

import MyCapabilitiesPage from "./page";

describe("MyCapabilitiesPage", () => {
  it("leads to where an application is revoked", () => {
    render(<MyCapabilitiesPage />);
    expect(
      screen.getByRole("link", { name: "Connected applications" }),
    ).toHaveAttribute("href", "/applications");
  });
});
