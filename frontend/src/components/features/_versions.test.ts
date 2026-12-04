import { describe, expect, it } from "vitest";

import { versionIdOf } from "./_versions";

describe("versionIdOf", () => {
  it.each([
    ["tenants/t/collections/c/objects/o/versions/v1", "v1"],
    ["", ""],
    ["tenants/t/collections/c/objects/o", ""],
    [undefined, ""],
  ])("%s -> %s", (name, want) => {
    expect(versionIdOf(name)).toBe(want);
  });
});
