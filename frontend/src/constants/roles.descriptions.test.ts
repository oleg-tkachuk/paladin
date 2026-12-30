import { describe, expect, it } from "vitest";

import { ASSIGNABLE_ROLES, ROLES, ROLE_DESCRIPTIONS } from "./roles";

describe("ROLE_DESCRIPTIONS", () => {
  // A role offered with its name alone is granted by guess.
  it.each([...ASSIGNABLE_ROLES, ROLES.platformAdmin])(
    "says what %s allows",
    (role) => {
      expect(ROLE_DESCRIPTIONS[role]).toMatch(/\.$/);
    },
  );
});
