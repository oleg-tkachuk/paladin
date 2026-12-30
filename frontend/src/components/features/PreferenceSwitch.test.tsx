import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { render, screen } from "@/test/utils";

import { PreferenceSwitch, type PreferenceOutcome } from "./PreferenceSwitch";

const open = (onChange: (on: boolean) => Promise<PreferenceOutcome>) =>
  render(
    <PreferenceSwitch
      id="s"
      label="Hints"
      hint="Show hints."
      checked={false}
      onChange={onChange}
    />,
  );

describe("PreferenceSwitch", () => {
  it.each([
    ["saved", "Saved"],
    ["unchanged", ""],
  ] as const)("says what came of it: %s", async (outcome, text) => {
    open(vi.fn(async () => outcome));
    await userEvent.click(screen.getByRole("switch", { name: "Hints" }));
    expect(screen.getByRole("status")).toHaveTextContent(text);
  });

  // A failed save moved the switch back without a word.
  it("says why a change was not saved", async () => {
    open(vi.fn().mockRejectedValue(new Error("unavailable")));
    await userEvent.click(screen.getByRole("switch", { name: "Hints" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Not saved: unavailable",
    );
    expect(screen.getByRole("status")).toBeEmptyDOMElement();
  });
});
