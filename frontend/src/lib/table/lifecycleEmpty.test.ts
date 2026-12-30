import { describe, expect, it, vi } from "vitest";

import {
  SHOW_ENDED_LABEL,
  SHOW_MORE_LABEL,
  lifecycleEmpty,
} from "./lifecycleEmpty";

const base = {
  what: "capabilities",
  searched: false,
  narrowed: false,
  loaded: 100,
};

describe("lifecycleEmpty", () => {
  it("never says no match while pages were not searched", () => {
    const load = vi.fn();
    const e = lifecycleEmpty({
      ...base,
      searched: true,
      more: { load, loading: false },
    });
    expect(e.message).toBe("No match in the first 100 capabilities.");
    expect(e.alternatives?.[0].label).toBe(SHOW_MORE_LABEL);
    e.alternatives?.[0].onClick();
    expect(load).toHaveBeenCalledOnce();
  });

  it("blames the filters once every page is searched", () => {
    expect(lifecycleEmpty({ ...base, searched: true })).toEqual({
      reason: "filtered",
    });
    expect(
      lifecycleEmpty({ ...base, narrowed: true, showEnded: vi.fn() }),
    ).toEqual({ reason: "filtered" });
  });

  it("says none is active, and offers the ended ones", () => {
    const showEnded = vi.fn();
    const e = lifecycleEmpty({ ...base, showEnded });
    expect(e.message).toBe("No active capabilities.");
    expect(e.alternatives).toEqual([
      { label: SHOW_ENDED_LABEL, onClick: showEnded },
    ]);
  });

  it("says there are none when ended ones are shown too", () => {
    expect(lifecycleEmpty(base)).toEqual({ reason: "empty" });
  });
});
