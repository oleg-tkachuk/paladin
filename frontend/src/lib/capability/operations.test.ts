import { describe, expect, it } from "vitest";

import { doesMoreThanRead } from "./operations";
import { audienceSubject } from "./planes";

describe("doesMoreThanRead", () => {
  it.each([
    ["get", false],
    ["list", false],
    ["put", true],
    ["delete", true],
    ["share", true],
    ["object:presign", true],
    // One the console does not know is not promised to be harmless.
    ["later-op", true],
  ])("%s: %s", (op, want) => {
    expect(doesMoreThanRead(op)).toBe(want);
  });
});

describe("audienceSubject", () => {
  it.each([
    ["paladin-data", "Objects"],
    ["data", "Objects"],
    ["paladin-mcp", "The MCP server"],
    ["other-service", "other-service"],
  ])("%s reads %s", (audience, want) => {
    expect(audienceSubject(audience)).toBe(want);
  });
});
