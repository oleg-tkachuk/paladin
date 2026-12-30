// How fast a budget is being spent, and when that would reach its cap.
import { timestampDate } from "@bufbuild/protobuf/wkt";

import type { TenantBudget } from "@/gen/paladin/admin/v1/tenant_budget_service_pb";
import type { Money } from "@/gen/google/type/money_pb";
import { budgetLimit } from "@/lib/format/budgetCeiling";
import { moneyFromNanos, moneyToNanos, unitOf } from "@/lib/format/money";

const DAY_MS = 86_400_000;
/** The furthest a pace is projected; past it the date says nothing useful. */
const HORIZON_DAYS = 365;

export interface SpendPace {
  perDay: Money;
  /** The day the cap is reached at this pace; null when it is not in sight. */
  reachesCapOn: Date | null;
}

/**
 * The spend per day since the period began, and the day it reaches the cap
 * if it goes on so. Null in a period's first day, whose average would be of
 * a few hours, and while nothing is spent. A cap the period closes ahead of
 * is not reached in it.
 */
export function spendPace(budget: TenantBudget, now: Date): SpendPace | null {
  if (!budget.periodStart) return null;
  const elapsedMs = now.getTime() - timestampDate(budget.periodStart).getTime();
  const spent = moneyToNanos(budget.spent);
  if (elapsedMs < DAY_MS || spent <= 0n) return null;
  const perDay = (spent * BigInt(DAY_MS)) / BigInt(elapsedMs);
  const pace: SpendPace = {
    perDay: moneyFromNanos(perDay, unitOf(budget.spent)),
    reachesCapOn: null,
  };
  const cap = budgetLimit(budget.budgetCeiling);
  if (!cap || perDay === 0n) return pace;
  const left = moneyToNanos(cap) - spent;
  if (left <= 0n) return pace;
  const days = Number(left) / Number(perDay);
  if (days > HORIZON_DAYS) return pace;
  const on = new Date(now.getTime() + days * DAY_MS);
  if (budget.periodEnd && on >= timestampDate(budget.periodEnd)) return pace;
  return { ...pace, reachesCapOn: on };
}
