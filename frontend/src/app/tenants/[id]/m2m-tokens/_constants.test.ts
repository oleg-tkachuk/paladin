import { describe, expect, it } from "vitest";

import type { APIToken } from "@/gen/paladin/admin/v1/api_token_service_pb";

import { isValidScope, scopeOptions, tokenLifecycle } from "./_constants";

const HOUR_S = 3600n;
const nowS = () => BigInt(Math.floor(Date.now() / 1000));
const token = (t: { revokedAt?: bigint; expiresAt?: bigint }) =>
  ({
    revokedAt: t.revokedAt === undefined ? undefined : { seconds: t.revokedAt },
    expiresAt: t.expiresAt === undefined ? undefined : { seconds: t.expiresAt },
  }) as unknown as APIToken;

describe("tokenLifecycle", () => {
  it.each([
    ["a token with no expiry", {}, "active"],
    ["a token yet to expire", { expiresAt: nowS() + HOUR_S }, "active"],
    ["a token past its expiry", { expiresAt: nowS() - HOUR_S }, "expired"],
    ["a revoked token", { revokedAt: nowS() - HOUR_S }, "revoked"],
    [
      "a revoked token since expired",
      { revokedAt: nowS() - HOUR_S, expiresAt: nowS() - 1n },
      "revoked",
    ],
  ] as const)("names %s %s", (_, t, want) => {
    expect(tokenLifecycle(token(t))).toBe(want);
  });
});

describe("isValidScope", () => {
  it.each([
    ["*", true],
    ["bucket:photos", true],
    ["collection:photos/invoices/2026", true],
    // The server matches a bucket and a collection, or refuses the prefix.
    ["collection:photos", false],
    ["collection:/invoices", false],
    ["object_key:photos/avatar.png", false],
    ["bucket:", false],
    ["photos", false],
  ])("reads %s as %s", (scope, valid) => {
    expect(isValidScope(scope)).toBe(valid);
  });
});

describe("scopeOptions", () => {
  it("offers each bucket once, then the collections in it", () => {
    const bucket = "storageBackends/main/buckets/photos";
    const options = scopeOptions([
      { bucket, collection: "invoices" },
      { bucket, collection: "scans/2026" },
      { bucket: "", collection: "unbound" },
    ]);
    expect(options.map((o) => o.value)).toEqual([
      "bucket:photos",
      "collection:photos/invoices",
      "collection:photos/scans/2026",
    ]);
    expect(options.every((o) => isValidScope(o.value))).toBe(true);
  });
});
