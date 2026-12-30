import { describe, expect, it } from "vitest";

import { GENERATED_PASSWORD_LENGTH, generatePassword } from "./password";

describe("generatePassword", () => {
  it("is long enough and has no letters that read alike", () => {
    const made = Array.from({ length: 50 }, generatePassword);
    for (const p of made) {
      expect(p).toHaveLength(GENERATED_PASSWORD_LENGTH);
      expect(p).not.toMatch(/[IlO01]/);
      expect(p).not.toContain("undefined");
    }
    expect(new Set(made).size).toBe(made.length);
  });
});
