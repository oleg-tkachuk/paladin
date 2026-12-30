import { describe, expect, it } from "vitest";

import { countLabel } from "./page";

describe("countLabel", () => {
  it("says when the server has more than the page read", () => {
    expect(countLabel({ rows: [1, 2, 3], more: false })).toBe("3");
    expect(countLabel({ rows: [1, 2, 3, 4, 5], more: true })).toBe("5+");
  });
});
