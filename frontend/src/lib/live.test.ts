import { describe, expect, it } from "vitest";

import { LIVE_DOT_CLASS, liveState, liveTitle } from "./live";

describe("liveState", () => {
  it.each([
    [{ live: false }, "paused"],
    [{ live: false, connected: true }, "paused"],
    [{ live: true }, "poll"],
    [{ live: true, connected: true }, "stream"],
    [{ live: true, connected: false }, "reconnecting"],
    [{ live: true, failing: true }, "failing"],
    [{ live: true, connected: true, failing: true }, "failing"],
    [{ live: false, failing: true }, "paused"],
  ] as const)("%j is %s", (opts, want) => {
    expect(liveState(opts)).toBe(want);
  });
});

describe("liveTitle", () => {
  it("names the polling interval in seconds", () => {
    expect(liveTitle("poll", 15_000)).toMatch(/every 15 s/);
  });
  it("says a failing view is not current, and does not pulse as if it were", () => {
    expect(liveTitle("failing")).toMatch(/last refresh failed/);
    expect(LIVE_DOT_CLASS.failing).toBe("bg-warning");
  });
  it("says a paused view is paused", () => {
    expect(liveTitle("paused")).toMatch(/^Paused/);
  });
});
