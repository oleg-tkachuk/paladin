import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import {
  AuditLogEntrySchema,
  type AuditLogEntry,
} from "@/gen/paladin/admin/v1/types_pb";

import {
  ACTIVITY_FILTER,
  activityRows,
  Outcome,
  resourceLabel,
} from "./activity";

const USER = "0199d3a0-0000-7000-8000-000000000001";
let id = 0;
const entry = (o: Partial<Omit<AuditLogEntry, "$typeName">>) =>
  create(AuditLogEntrySchema, {
    entryId: `e-${++id}`,
    action: "/paladin.admin.v1.TenantService/PurgeTenant",
    actorSubject: USER,
    ...o,
  });

const restart = () =>
  entry({
    action: "iam.bootstrap_admin.reset",
    actorSubject: "system:bootstrap",
  });

describe("ACTIVITY_FILTER", () => {
  // The console saves recent items as pages are opened: five visits pushed
  // every real change off the card.
  it("leaves out idle restarts and saved settings", () => {
    expect(ACTIVITY_FILTER).toBe(
      'action != "iam.bootstrap_backend.noop" && ' +
        'action != "/paladin.iam.v1.UserSettingsService/UpdateMine"',
    );
  });
});

describe("activityRows", () => {
  it("says what was done and to what", () => {
    expect(
      activityRows([entry({ resourceName: "tenants/acme" })])[0],
    ).toMatchObject({
      action: "Purge tenant",
      target: "acme",
      outcome: Outcome.Done,
      reason: "",
    });
  });

  it.each([
    ["permission_denied: not yours", Outcome.Refused, "not yours"],
    ["internal: disk full", Outcome.Failed, "disk full"],
  ])("reads %s as an outcome", (errorMessage, outcome, reason) => {
    expect(activityRows([entry({ errorMessage })])[0]).toMatchObject({
      outcome,
      reason,
    });
  });

  // Every restart logs the same step; a morning of them must not push out
  // what people did.
  it("folds the platform's repeats into the latest, with a count", () => {
    const latest = restart();
    const rows = activityRows([latest, entry({}), restart(), restart()]);
    expect(rows.map((r) => [r.entry.entryId, r.count])).toEqual([
      [latest.entryId, 3],
      [rows[1].entry.entryId, 1],
    ]);
  });

  it("never folds a person's", () => {
    const again = () => entry({ resourceName: "tenants/acme" });
    expect(activityRows([again(), again()])).toHaveLength(2);
  });

  it("shows no more than asked", () => {
    expect(activityRows([entry({}), entry({}), entry({})], 2)).toHaveLength(2);
  });
});

describe("resourceLabel", () => {
  it("is the name's last part, an id cut", () => {
    expect(resourceLabel("tenants/acme/buckets/logs")).toBe("logs");
    expect(resourceLabel(`users/${USER}`).length).toBeLessThan(USER.length);
    expect(resourceLabel("")).toBe("");
  });
});
