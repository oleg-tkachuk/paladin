import { describe, expect, it } from "vitest";

import { POLICY_ACTIONS } from "@/lib/policyActions";

import { DEFAULT_ACTION } from "./_TestSuite";

describe("TestSuite default action", () => {
  it("is declared in the Cedar schema", () => {
    expect(POLICY_ACTIONS).toContain(DEFAULT_ACTION);
  });
});
