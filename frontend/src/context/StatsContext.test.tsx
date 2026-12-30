import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";

const h = vi.hoisted(() => ({ shell: {} as Record<string, unknown> }));
vi.mock("@/context/ShellContext", () => ({ useShell: () => h.shell }));

import { StatsProvider, useStats } from "./StatsContext";

function Probe() {
  const { version, health } = useStats();
  return <p>{`${version?.version ?? "none"} ${health?.role ?? "none"}`}</p>;
}

const ok = (data: object) => ({ status: "ok", data });
const down = { status: "unavailable", reason: "no route", data: null };

describe("StatsProvider", () => {
  // One failed read used to take the other's answer with it.
  it.each([
    ["the health past a failed version", down, ok({ role: "iam" }), "none iam"],
    [
      "the version past a failed health",
      ok({ version: "1.2.0" }),
      down,
      "1.2.0 none",
    ],
  ])("keeps %s", (_, version, health, want) => {
    h.shell = { version, health, lastUpdated: null, refresh: vi.fn() };
    render(
      <StatsProvider>
        <Probe />
      </StatsProvider>,
    );
    expect(screen.getByText(want)).toBeInTheDocument();
  });
});
