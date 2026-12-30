import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { describe, expect, it } from "vitest";

import { CONFIG_SECTION_ABOUT } from "./configSections";

describe("CONFIG_SECTION_ABOUT", () => {
  it("has a line for each block the reference lists, and no other", () => {
    const doc = readFileSync(
      resolve(__dirname, "../../../docs/configuration.md"),
      "utf8",
    );
    const table = /\| Block \| Owns \|\n([\s\S]*?)\n\n/.exec(doc)![1];
    const blocks = [...table.matchAll(/^\| `(\w+)` \|/gm)].map((m) => m[1]);
    expect(Object.keys(CONFIG_SECTION_ABOUT).sort()).toEqual(blocks.sort());
  });
});
