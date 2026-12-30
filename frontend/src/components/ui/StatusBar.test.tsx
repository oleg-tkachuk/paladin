import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { TooltipProvider } from "./Tooltip";
import {
  StatusBar,
  statusSegments,
  statusSummary,
  tallyStatus,
} from "./StatusBar";

const SEGMENTS = [
  { tone: "success" as const, label: "Healthy", count: 6 },
  { tone: "danger" as const, label: "Error", count: 2 },
  { tone: "suspended" as const, label: "Maintenance", count: 0 },
];

describe("statusSegments", () => {
  it("drops empty states and puts what needs attention first", () => {
    expect(statusSegments(SEGMENTS).map((s) => s.label)).toEqual([
      "Error",
      "Healthy",
    ]);
  });

  it("says the tally in words", () => {
    expect(statusSummary(SEGMENTS)).toBe("2 Error · 6 Healthy");
  });
});

describe("tallyStatus", () => {
  it("counts each item once under the state it leads with", () => {
    const rows = [{ ok: true }, { ok: false }, { ok: true }];
    expect(
      tallyStatus(rows, (r) =>
        r.ok
          ? { label: "Healthy", tone: "success" as const }
          : { label: "Error", tone: "danger" as const },
      ),
    ).toEqual([
      { tone: "success", label: "Healthy", count: 2 },
      { tone: "danger", label: "Error", count: 1 },
    ]);
  });
});

describe("StatusBar", () => {
  it("draws each state as wide as its share and names the tally", () => {
    const { container } = render(
      <TooltipProvider>
        <StatusBar segments={SEGMENTS} />
      </TooltipProvider>,
    );
    expect(
      screen.getByRole("img", { name: "2 Error · 6 Healthy" }),
    ).toBeVisible();
    const danger = container.querySelector('[data-tone="danger"]');
    expect(danger).toHaveStyle({ width: "25%" });
  });

  it("offers each state to narrow by, the chosen one pressed", async () => {
    const onSelect = vi.fn();
    render(
      <TooltipProvider>
        <StatusBar
          segments={SEGMENTS}
          selected={["Error"]}
          onSelect={onSelect}
        />
      </TooltipProvider>,
    );
    expect(screen.getByRole("button", { name: "2 Error" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    await userEvent.click(screen.getByRole("button", { name: "6 Healthy" }));
    expect(onSelect).toHaveBeenCalledWith("Healthy");
  });

  it("draws nothing for a list of one", () => {
    const { container } = render(
      <StatusBar
        segments={[{ tone: "success", label: "Healthy", count: 1 }]}
      />,
    );
    expect(container).toBeEmptyDOMElement();
  });
});
