import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { describe, expect, it } from "vitest";

import { ReplayCoverageSchema } from "@/gen/paladin/admin/v1/policy_service_pb";
import {
  coverageGaps,
  coverageLine,
  isUnfaithful,
  replayRun,
} from "./policyReplay";

const covered = {
  recordedFrom: timestampFromDate(new Date("2026-12-20T00:00:00Z")),
  calls: BigInt(1200),
  groups: 4,
  inputsReplayed: 40,
};

describe("replayRun", () => {
  it("covers the interval up to now", () => {
    const now = Date.parse("2026-12-25T00:00:00Z");
    const run = replayRun(
      { resourceName: "tenants/t", cedarPolicy: "", resourceVersion: "1" },
      "1d",
      now,
    );
    expect(run.endMs).toBe(now);
    expect(new Date(run.startMs).toISOString()).toBe(
      "2026-12-24T00:00:00.000Z",
    );
  });
});

// A replay that found nothing because it saw nothing must not read as safe.
describe("coverage", () => {
  it("says an empty record proves nothing", () => {
    expect(coverageLine(undefined)).toMatch(/says nothing about the draft/);
    expect(coverageLine(create(ReplayCoverageSchema))).toMatch(
      /says nothing about the draft/,
    );
  });

  it("says what the report rests on, and has no gaps when there are none", () => {
    const c = create(ReplayCoverageSchema, covered);
    expect(coverageLine(c)).toMatch(/1,200 recorded calls since 2026-12-/);
    expect(coverageGaps(c)).toEqual([]);
    expect(isUnfaithful(c)).toBe(false);
  });

  it("names every gap, and counts a group without a collection once", () => {
    const gaps = coverageGaps(
      create(ReplayCoverageSchema, {
        ...covered,
        hoursWithoutRecording: 1,
        callsNotRecorded: BigInt(5),
        groupsNotReplayed: 3,
        groupsWithoutCollection: 2,
        inputsUndetermined: 7,
        filtersListings: true,
      }),
    );
    expect(gaps).toEqual([
      expect.stringMatching(/for 1 hour of/),
      expect.stringMatching(/^5 calls were lost/),
      expect.stringMatching(/^1 of 4 groups of calls had no input/),
      expect.stringMatching(/^2 groups of calls left out/),
      expect.stringMatching(/^7 inputs undetermined/),
      expect.stringMatching(/listings/),
    ]);
  });
});
