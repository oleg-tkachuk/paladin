import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { UserCapabilitySchema } from "@/gen/paladin/iam/v1/user_service_pb";

import {
  EVERY_OBJECT_REACH,
  NO_LIMITS,
  limitsText,
  objectReach,
} from "./userCapabilityReach";

const TENANT = "0190a000-0000-7000-8000-000000000001";
const cap = (init: MessageInitShape<typeof UserCapabilitySchema>) =>
  create(UserCapabilitySchema, { audience: ["paladin-data"], ...init });
const UNLIMITED = {
  requestCeiling: { case: "unlimitedRequests", value: true },
  budgetCeiling: { case: "unlimitedBudget", value: true },
} as const;

describe("objectReach", () => {
  it("names the resources, those of the tenant by collection", () => {
    const c = cap({
      ...UNLIMITED,
      resourcePrefixes: [`object://${TENANT}/docs/`],
      resourceUris: ["object://other/x/y"],
    });
    expect(objectReach(c, TENANT)).toBe("docs, object://other/x/y");
  });

  it("says every object where nothing narrows it", () => {
    expect(objectReach(cap(UNLIMITED), TENANT)).toBe(EVERY_OBJECT_REACH);
  });

  it("says nothing of one that reaches no objects", () => {
    const c = cap({ ...UNLIMITED, audience: ["paladin-admin"] });
    expect(objectReach(c, TENANT)).toBeNull();
  });

  it("does not guess for a server that does not say", () => {
    expect(objectReach(cap({}), TENANT)).toBeNull();
    expect(limitsText(cap({}))).toBeNull();
  });
});

describe("limitsText", () => {
  it.each([
    [UNLIMITED, NO_LIMITS],
    [
      { ...UNLIMITED, requestCeiling: { case: "maxRequests", value: 1n } },
      "at most 1 request",
    ],
    [
      {
        requestCeiling: { case: "maxRequests", value: 20n },
        budgetCeiling: {
          case: "maxBudget",
          value: { currencyCode: "USD", units: 0n, nanos: 0 },
        },
      },
      "at most 20 requests, a budget of US$0.00",
    ],
  ] as const)("case %#", (init, text) => {
    expect(limitsText(cap(init))).toBe(text);
  });
});
