import { readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";

import { POLICY_ACTIONS } from "./policyActions";

// The schema the server resolves simulated actions against.
const SCHEMA = readFileSync(
  join(__dirname, "../../../backend/policies/schema.cedarschema"),
  "utf8",
);

// Every name inside an `action "A", "B" appliesTo` declaration.
function declaredActions(schema: string): string[] {
  return [...schema.matchAll(/^action\s+([^{]+?)\s+appliesTo/gms)].flatMap(
    (decl) => [...decl[1].matchAll(/"([^"]+)"/g)].map((m) => m[1]),
  );
}

describe("POLICY_ACTIONS", () => {
  it("is what the Cedar schema declares", () => {
    expect(POLICY_ACTIONS.length).toBeGreaterThan(0);
    expect(POLICY_ACTIONS).toEqual(declaredActions(SCHEMA));
  });
});
