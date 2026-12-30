import { describe, expect, it } from "vitest";
import {
  MIGRATION_CLEANED,
  MIGRATION_COMPLETED,
  MIGRATION_FAILED,
  MIGRATION_MOVING,
  MIGRATION_PROVISIONING,
  MIGRATION_ROLLING_BACK,
  canCancelMigration,
  migrationCancelWarning,
  migrationInFlight,
  migrationRefusalText,
  migrationStateLabel,
  parseRetentionHours,
} from "./storageMigration";

describe("storageMigration", () => {
  it.each([
    [MIGRATION_PROVISIONING, true],
    [MIGRATION_MOVING, true],
    [MIGRATION_COMPLETED, true],
    [MIGRATION_ROLLING_BACK, false],
    [MIGRATION_FAILED, false],
    [MIGRATION_CLEANED, false],
  ])("cancel offered for %s: %s", (state, want) => {
    expect(canCancelMigration(state)).toBe(want);
  });

  it.each([
    [MIGRATION_PROVISIONING, true],
    [MIGRATION_MOVING, true],
    [MIGRATION_ROLLING_BACK, true],
    [MIGRATION_COMPLETED, false],
    [MIGRATION_FAILED, false],
    [MIGRATION_CLEANED, false],
  ])("polled in %s: %s", (state, want) => {
    expect(migrationInFlight(state)).toBe(want);
  });

  it("names a collection the rules refused to bind back, and says nothing for none", () => {
    expect(migrationRefusalText("")).toBeNull();
    expect(migrationRefusalText("docs")).toMatch(
      /Collection "docs" cannot be bound to the source bucket again/,
    );
  });

  it("says a provisioning cancel moves nothing, and a later one moves objects back", () => {
    expect(migrationCancelWarning(MIGRATION_PROVISIONING)).toMatch(
      /fails at once/,
    );
    expect(migrationCancelWarning(MIGRATION_MOVING)).toMatch(
      /goes back to the shared bucket/,
    );
  });
});

describe("parseRetentionHours", () => {
  it.each([
    ["", null],
    ["  ", null],
    ["1", 1],
    ["48", 48],
    ["0", undefined],
    ["-1", undefined],
    ["1.5", undefined],
    ["1e300", undefined],
    ["soon", undefined],
  ])("%j → %s", (typed, want) => {
    expect(parseRetentionHours(typed)).toBe(want);
  });
});

describe("migrationStateLabel", () => {
  it("puts a state in words, and shows an unknown one as sent", () => {
    expect(migrationStateLabel("rolling_back")).toBe("Rolling back");
    expect(migrationStateLabel("cleaned")).toBe("Completed");
    expect(migrationStateLabel("mystery")).toBe("mystery");
  });
});
