import { readFileSync, readdirSync } from "node:fs";
import { join, relative } from "node:path";

import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

import { REFRESH_LABEL, RefreshButton } from "./RefreshButton";

describe("RefreshButton", () => {
  it("reads again when pressed, and not while a read runs", async () => {
    const onClick = vi.fn();
    const { rerender } = render(<RefreshButton onClick={onClick} />);
    await userEvent.click(screen.getByRole("button", { name: REFRESH_LABEL }));
    expect(onClick).toHaveBeenCalledTimes(1);
    rerender(<RefreshButton onClick={onClick} busy />);
    const button = screen.getByRole("button", { name: REFRESH_LABEL });
    await userEvent.click(button);
    expect(onClick).toHaveBeenCalledTimes(1);
    // Still there for the keyboard: a disabled button loses the focus.
    expect(button).toBeEnabled();
    expect(button).toHaveFocus();
    expect(button).toHaveAttribute("aria-busy", "true");
  });
});

// It was a word on ten pages and an icon on fifteen. The operations drawer
// keeps a borderless one of its own, in a header of borderless buttons.
describe("refreshing a page", () => {
  const SRC = join(__dirname, "..", "..");
  const OWN = new Set([
    "components/ui/RefreshButton.tsx",
    "components/BackgroundOpsDrawer.tsx",
  ]);
  const sources = (dir: string): string[] =>
    readdirSync(dir, { withFileTypes: true }).flatMap((e) => {
      const path = join(dir, e.name);
      if (e.isDirectory()) return e.name === "gen" ? [] : sources(path);
      return /\.tsx$/.test(e.name) && !/\.test\./.test(e.name) ? [path] : [];
    });

  it("goes through RefreshButton everywhere", () => {
    const handRolled = sources(SRC)
      .filter((f) => !OWN.has(relative(SRC, f)))
      .filter((f) =>
        /aria-label="Refresh|<ArrowPathIcon[^>]*>\s*Refresh\b/.test(
          readFileSync(f, "utf8"),
        ),
      )
      .map((f) => relative(SRC, f));
    expect(handRolled).toEqual([]);
  });
});
