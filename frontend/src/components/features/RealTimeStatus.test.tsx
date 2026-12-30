import { beforeEach, describe, expect, it, vi } from "vitest";

import { render, screen } from "@/test/utils";
import { ROLES } from "@/constants/roles";
import { ComponentStatus } from "@/gen/paladin/iam/v1/health_service_pb";

const h = vi.hoisted(() => ({
  roles: [] as string[],
  read: vi.fn(),
  iam: {} as Record<string, unknown>,
}));
vi.mock("@/context/AuthContext", () => ({
  useAuth: () => ({ user: { roles: h.roles } }),
}));
vi.mock("@/context/StatsContext", () => ({ useStats: () => h.iam }));
vi.mock("@/lib/connect/client", () => ({
  adminSystemClient: { getPlatformHealth: h.read },
}));
vi.mock("@/lib/platformHealth", () => ({
  healthAllFromResponse: (r: unknown) => r,
}));

import { RealTimeStatus } from "./RealTimeStatus";

const role = (name: string, status: string) => ({
  role: name,
  status,
  components: [],
});

beforeEach(() => {
  h.roles = [ROLES.platformAdmin];
  h.read.mockReset();
  h.iam = { health: null, healthStatus: "loading" };
});

describe("RealTimeStatus", () => {
  // It read the IAM role alone, and called a dead worker "Live".
  it("is every role's health, and leads to the page that explains it", async () => {
    h.read.mockResolvedValue({
      roles: [role("api", "healthy"), role("worker", "unhealthy")],
    });
    render(<RealTimeStatus />);
    expect(
      await screen.findByRole("link", { name: "Platform health: unhealthy" }),
    ).toHaveAttribute("href", "/health");
  });

  it("tells waiting from unreachable", async () => {
    h.read.mockRejectedValue(new Error("no route"));
    render(<RealTimeStatus />);
    expect(screen.getByText("Checking")).toBeInTheDocument();
    expect(await screen.findByText("Unreachable")).toBeInTheDocument();
  });

  it("names the IAM role to a user who may read no other", () => {
    h.roles = [ROLES.tenantUser];
    h.iam = {
      health: { status: ComponentStatus.HEALTHY },
      healthStatus: "ok",
    };
    render(<RealTimeStatus />);
    expect(screen.getByText("IAM healthy")).toBeInTheDocument();
    expect(screen.queryByRole("link")).toBeNull();
    expect(h.read).not.toHaveBeenCalled();
  });
});
