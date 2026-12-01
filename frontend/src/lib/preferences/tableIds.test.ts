import { describe, expect, it } from "vitest";

import { TABLE_IDS } from "./tableIds";

describe("TABLE_IDS", () => {
  it("gives every list an entry of its own", () => {
    const ids = Object.values(TABLE_IDS);
    expect(new Set(ids).size).toBe(ids.length);
  });

  // Stored keys: a renamed one would drop every user's saved preferences
  // for the lists that shipped before the map did.
  it.each([
    ["audit"],
    ["buckets"],
    ["collections"],
    ["m2mTokens"],
    ["objects"],
    ["storageBackends"],
    ["tenantAudit"],
    ["tenantCollections"],
    ["tenants"],
    ["trash"],
    ["users"],
  ] as const)("keeps the stored key %s", (id) => {
    expect(TABLE_IDS[id]).toBe(id);
  });
});
