import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { describe, expect, it } from "vitest";

import { MoneySchema } from "@/gen/google/type/money_pb";
import { TenantBudgetSchema } from "@/gen/paladin/admin/v1/tenant_budget_service_pb";

import { spendPace } from "./pace";

const usd = (units: bigint) =>
  create(MoneySchema, { currencyCode: "USD", units });
const day = (d: string) => new Date(`${d}T00:00:00Z`);
const budget = (spent: bigint, cap?: bigint, end?: string) =>
  create(TenantBudgetSchema, {
    spent: usd(spent),
    periodStart: timestampFromDate(day("2026-03-01")),
    periodEnd: end ? timestampFromDate(day(end)) : undefined,
    budgetCeiling:
      cap === undefined
        ? { case: undefined }
        : { case: "maxBudget", value: usd(cap) },
  });
const NOW = day("2026-03-11");

describe("spendPace", () => {
  it("averages the period so far and projects the day the cap is reached", () => {
    const pace = spendPace(budget(50n, 100n), NOW);
    expect(pace?.perDay).toMatchObject({ units: 5n, currencyCode: "USD" });
    expect(pace?.reachesCapOn).toEqual(day("2026-03-21"));
  });

  it.each([
    ["no cap", budget(50n)],
    ["the cap already reached", budget(100n, 100n)],
    ["a period that closes first", budget(50n, 100n, "2026-03-15")],
    ["a cap years away", budget(1n, 1_000_000n)],
  ])("projects no day for %s", (_, b) => {
    const pace = spendPace(b, NOW);
    expect(pace).not.toBeNull();
    expect(pace?.reachesCapOn).toBeNull();
  });

  it("says nothing in the first day, or with nothing spent", () => {
    expect(
      spendPace(budget(50n, 100n), new Date("2026-03-01T05:00:00Z")),
    ).toBeNull();
    expect(spendPace(budget(0n, 100n), NOW)).toBeNull();
  });
});
