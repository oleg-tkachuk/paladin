"use client";

// Tenant Budget tab — pulled out of the legacy /tenant-budgets
// page (deleted in this commit). Snapshot + Set form for the
// per-tenant aggregate spend cap that backs the capability
// subsystem's two-phase Charge.
//
// Differences from the legacy page:
//   - tenantId comes from useTenant() (URL-bound) instead of
//     useScope() (auth-bound), so platform-admins can edit any
//     tenant's budget by navigating into it.
//   - No PageHeader: the parent TenantLayout already drew the
//     page chrome. We render a focused header band like the Collection /
//     Bucket detail layouts.
//   - No "Pick a tenant from the top bar" empty-state — the URL
//     pins the tenant.
//
// Behaviour parity with /tenant-budgets is otherwise verbatim:
// NOT_FOUND → "no budget configured" + Set form to create the
// first one. Closing the period is its own action (ClosePeriod).

import { useState } from "react";
import Link from "next/link";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  BanknotesIcon,
  CheckCircleIcon,
  ExclamationTriangleIcon,
} from "@heroicons/react/24/outline";
import { ConnectError, Code } from "@connectrpc/connect";
import { timestampDate, timestampFromDate } from "@bufbuild/protobuf/wkt";

import { RefreshButton } from "@/components/ui/RefreshButton";
import { Card, CardTitle, CardHeader, CardContent } from "@/components/ui/Card";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Badge } from "@/components/ui/badge";
import { Skeleton } from "@/components/ui/Skeleton";
import { useNotification } from "@/components/ui/Notification";
import { tenantBudgetClient } from "@/lib/connect/client";
import { notFoundIsAnswer } from "@/lib/connect/expected";
import { cn } from "@/lib/utils";
import { T } from "@/lib/ui/typography";
import {
  ABSTRACT_UNIT_CODE,
  UNIT_CODES,
  formatMoney,
  moneyFromDecimal,
  moneyPercent,
  moneyToDecimal,
  moneyToNanos,
  NANOS_DECIMALS,
  unitOf,
} from "@/lib/format/money";
import { MoneySchema } from "@/gen/google/type/money_pb";
import { create } from "@bufbuild/protobuf";
import {
  budgetCeiling,
  budgetLimit,
  budgetUnit as ceilingUnit,
} from "@/lib/format/budgetCeiling";
import { LimitInput } from "@/components/ui/LimitInput";
import { Select } from "@/components/ui/Select";
import { isAbortError, errorMessage, nextStep } from "@/hooks/errorContract";

import { useTenant, useTenantChangesBlocked } from "../tenant-context";
import { canManageTenantBudgets } from "@/constants/roles";
import { useAuth } from "@/context/AuthContext";
import { Timestamp } from "@/components/Timestamp";
import { usePlatformCurrency } from "@/hooks/usePlatformCurrency";
import { Confirmation } from "@/components/ui/Confirmation";
import { HelpTip } from "@/components/ui/HelpTip";
import { useConfirmation } from "@/hooks/useConfirmation";
import type { TenantBudget } from "@/gen/paladin/admin/v1/tenant_budget_service_pb";
import { formatDate } from "@/lib/format/locale";
import { tenantBillingHref } from "@/lib/navigation/hrefs";
import { budgetStanding } from "@/lib/resourceStatus";
import { STATUS_TONE } from "@/lib/ui/status";
import { customRange } from "@/components/features/billing/period";
import {
  querySuffix,
  withPeriod,
} from "@/components/features/billing/periodParams";
import { ClosePeriod } from "./ClosePeriod";
import { spendPace } from "./pace";
import { Duration } from "@/components/Duration";
import { TenantReservations } from "@/components/features/billing/TenantReservations";
import { invalidateTenantReservations } from "@/lib/queries/tenantReservations";

/** The form's fields, as strings where the inputs hold strings. */
interface BudgetForm {
  maxBudget: string;
  // "No cap" is its own value on the wire, not a 0: a zero cap allows no
  // spend.
  unlimited: boolean;
  /**
   * The unit chosen, or null for the platform's currency
   * (capability.currency): a new budget is sent with no unit, so the server
   * applies its own setting.
   */
  unitCode: string | null;
  /** The close date, yyyy-mm-dd in UTC; blank leaves the period open-ended. */
  periodEnd: string;
}

/** The form as it opens on a budget; a tenant with none starts unlimited. */
function formOf(budget: TenantBudget | null): BudgetForm {
  if (!budget) {
    return { maxBudget: "", unlimited: true, unitCode: null, periodEnd: "" };
  }
  const limit = budgetLimit(budget.budgetCeiling);
  return {
    maxBudget: limit === undefined ? "" : moneyToDecimal(limit),
    unlimited: limit === undefined,
    unitCode:
      ceilingUnit(budget.budgetCeiling) || budget.spent?.currencyCode || null,
    periodEnd: budget.periodEnd
      ? timestampDate(budget.periodEnd).toISOString().slice(0, DAY_LENGTH)
      : "",
  };
}

/** How many characters of an ISO instant are its day. */
const DAY_LENGTH = "yyyy-mm-dd".length;

const sameForm = (a: BudgetForm, b: BudgetForm) =>
  a.unlimited === b.unlimited &&
  (a.unlimited || a.maxBudget === b.maxBudget) &&
  a.unitCode === b.unitCode &&
  a.periodEnd === b.periodEnd;

const UNIT_OPTIONS = UNIT_CODES.map((u) => ({ value: u, label: unitLabel(u) }));

function unitLabel(unit: string): string {
  return unit === ABSTRACT_UNIT_CODE ? "Units (no currency)" : unit;
}

export default function TenantBudgetPage() {
  const changesBlocked = useTenantChangesBlocked();
  const { user } = useAuth();
  const canSet = canManageTenantBudgets(user?.roles ?? []);
  const tenant = useTenant();
  const tenantId = tenant.tenantId;
  const { showNotification } = useNotification();

  const budgetQuery = useQuery({
    queryKey: ["tenantBudget", tenantId],
    retry: false, // queryFn toasts real failures; NotFound is a normal state.
    queryFn: async ({ signal }) => {
      try {
        const res = await tenantBudgetClient.getTenantBudget(
          { tenantId },
          notFoundIsAnswer({ signal }),
        );
        return { budget: res.budget ?? null, notFound: false };
      } catch (err) {
        // An aborted query is not a failure the operator needs to see:
        // TanStack cancels in-flight reads on unmount and on supersede.
        if (isAbortError(err)) throw err;
        // No budget row yet is a normal "Create budget" state, not an error.
        if (err instanceof ConnectError && err.code === Code.NotFound) {
          return { budget: null, notFound: true };
        }
        showNotification({
          type: "error",
          title: "Load failed",
          message: errorMessage(err, "Failed to load tenant budget"),
        });
        throw err;
      }
    },
  });
  const budget = budgetQuery.data?.budget ?? null;
  const notFound = budgetQuery.data?.notFound ?? false;
  const loading = budgetQuery.isFetching;
  // Distinct from `loading`: true only until the first read resolves. Submit is
  // held on this, never on isFetching — a background refetch must not disable
  // Apply out from under an operator who is already clicking it.
  const initialising = budgetQuery.isPending;
  const fetchBudget = () => budgetQuery.refetch();
  const queryClient = useQueryClient();
  // Refresh reads the holds again with the budget: the reserved figure and
  // the list of holds that make it up must not disagree.
  const refresh = () => {
    void fetchBudget();
    void invalidateTenantReservations(queryClient, tenantId);
  };

  // The form, and the budget it was filled from. A budget that arrives while
  // the form holds edits — Refresh, a remount, the read after a save — leaves
  // them alone, and the version sent stays the one they were made against; it
  // fills the form as soon as the edits are gone. Adjusted in render, not an
  // effect; `budget` keeps its identity while its data does not change.
  const [seededFrom, setSeededFrom] = useState(budget);
  const [form, setForm] = useState<BudgetForm>(() => formOf(budget));
  const changed = !sameForm(form, formOf(seededFrom));
  const seed = (from: TenantBudget | null) => {
    setSeededFrom(from);
    setForm(formOf(from));
  };
  if (budget !== seededFrom && !changed) seed(budget);
  const edit = (patch: Partial<BudgetForm>) =>
    setForm((prev) => ({ ...prev, ...patch }));

  const platformCurrency = usePlatformCurrency();
  // What the picker shows: the choice, else the platform's currency.
  const shownUnit = form.unitCode ?? platformCurrency;
  const [submitting, setSubmitting] = useState(false);
  const { shown: saved, confirm: confirmSaved } = useConfirmation();

  // Straight to Money, never through a float: "0.1" is exactly 100000000
  // nanos. Zero is a cap that allows no spend. Null is no amount at all.
  const unit = form.unitCode ?? "";
  const typedCap = form.unlimited
    ? create(MoneySchema, { currencyCode: unit })
    : moneyFromDecimal(form.maxBudget, unit);
  const capEmpty = !form.unlimited && !form.maxBudget.trim();
  const capError =
    typedCap === null && !capEmpty
      ? `Enter an amount of 0 or more, with at most ${NANOS_DECIMALS} decimals.`
      : null;
  const capBelowSpent =
    !form.unlimited &&
    typedCap !== null &&
    moneyToNanos(typedCap) < moneyToNanos(budget?.spent);
  // Why the form cannot be sent, said beside its button.
  const holdReason =
    changesBlocked ??
    (budgetQuery.isError
      ? "The budget could not be read."
      : capEmpty
        ? "Enter a cap, or choose Unlimited."
        : capError
          ? "The cap is not an amount."
          : budget && !changed
            ? "Nothing has changed."
            : null);

  // A write answers with the budget it left, which stands for the stored one
  // until the read after it lands: a read that fails must not bring back the
  // figures from before the write.
  const keep = (after: TenantBudget | undefined) => {
    if (after) {
      queryClient.setQueryData(["tenantBudget", tenantId], {
        budget: after,
        notFound: false,
      });
    }
  };

  // Fills the form from the budget as it is stored now, edits or not.
  const reseed = async () => {
    const { data } = await fetchBudget();
    if (data) seed(data.budget);
  };

  const handleSubmit = async (e?: React.FormEvent) => {
    e?.preventDefault();
    if (holdReason !== null || typedCap === null) return;
    setSubmitting(true);
    try {
      const res = await tenantBudgetClient.setTenantBudget({
        tenantId,
        budgetCeiling: budgetCeiling(form.unlimited, typedCap, unit),
        // The spend is cleared by closing the period, never by an edit.
        resetSpend: false,
        // OCC guard. "0" asserts no row exists yet — the create case — and is
        // itself rejected if someone created one in the meantime. Anything
        // else is the version the form was filled from: not the latest read,
        // which a refetch during an edit moves forward while the form keeps
        // the operator's values, and which would then carry a stale edit
        // straight over another operator's change.
        resourceVersion: seededFrom?.resourceVersion || "0",
        // Blank removes the close date. One left as it was is sent as stored:
        // the field holds its day, and the stored instant may be within it.
        periodEnd:
          form.periodEnd === formOf(seededFrom).periodEnd
            ? seededFrom?.periodEnd
            : form.periodEnd
              ? timestampFromDate(new Date(`${form.periodEnd}T00:00:00Z`))
              : undefined,
      });
      keep(res.budget);
      await reseed();
      confirmSaved();
    } catch (err) {
      // Aborted is the OCC guard, not a fault: the row moved under us. Refetch
      // so the form reflects what is actually stored before the operator
      // decides whether they still want their change.
      if (err instanceof ConnectError && err.code === Code.Aborted) {
        // The stored row wins: the form shows what actually landed.
        await reseed();
        showNotification({
          type: "error",
          title: "Budget changed elsewhere",
          message:
            "Someone else updated this budget while you were editing. " +
            "The form now shows the current values — re-apply if you still want your change.",
        });
        return;
      }
      const msg = errorMessage(err, "Update failed");
      showNotification({ type: "error", title: "Update failed", message: msg });
    } finally {
      setSubmitting(false);
    }
  };

  const spent = budget?.spent;
  const cap = budgetLimit(budget?.budgetCeiling);
  // Display fallback when an existing budget row carries no unit.
  // XXX is correct: rendering "$0.00" for what's actually metering
  // would lie about the configured currency.
  const budgetUnit = ceilingUnit(budget?.budgetCeiling) || unitOf(spent);
  const capped = cap !== undefined;
  const reading = budgetStanding(budget);
  // A cap of zero is reached before anything is spent. Holds take what is
  // left of the bar after the spend: they count against the cap as it does.
  const pct = reading.pct ?? 0;
  const heldPct = capped
    ? Math.min(100 - pct, moneyPercent(budget?.reserved, cap) ?? 0)
    : 0;
  const overCap = reading.overCap;
  const [openedAt] = useState(() => new Date());
  const pace = budget ? spendPace(budget, openedAt) : null;
  const spentHref = budget?.periodStart
    ? `${tenantBillingHref(tenant.slug || tenantId)}${querySuffix(
        withPeriod(new URLSearchParams(), {
          preset: "custom",
          ...customRange({
            start: timestampDate(budget.periodStart),
            end: openedAt,
          }),
        }),
      )}`
    : null;

  // Nothing was read, so there is no budget to change and no knowing that
  // there is none to create.
  const unread = budgetQuery.isError && !budgetQuery.data;

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div>
          <h2 className="text-lg font-semibold">Budget</h2>
          <p className={cn(T.helper, "max-w-prose")}>
            Aggregate spend cap for{" "}
            <span className="font-mono">{tenant.displayName}</span>. Capability
            charges count toward it; new ones are refused once it is reached.{" "}
            <HelpTip topic="charge" />
          </p>
        </div>
        <RefreshButton onClick={refresh} busy={loading} />
      </div>

      {/* Snapshot */}
      <Card className="p-6">
        {loading && !budget ? (
          <div className="space-y-3">
            <Skeleton className="h-6 w-1/3" />
            <Skeleton className="h-4 w-1/2" />
            <Skeleton className="h-3 w-full" />
          </div>
        ) : notFound ? (
          <div className="flex items-start gap-3 text-sm">
            <BanknotesIcon className="mt-0.5 size-5 text-muted-foreground" />
            <div>
              <p className="font-medium">No budget configured.</p>
              <p className="text-muted-foreground">
                {canSet
                  ? "Set a cap below to activate server-side enforcement. "
                  : ""}
                While unlimited, capability charges still accumulate but never
                reject.
              </p>
            </div>
          </div>
        ) : budget ? (
          <div className="space-y-4">
            <div className="flex flex-wrap items-baseline gap-x-6 gap-y-2">
              <div>
                <Label className="text-xs text-muted-foreground">Spent</Label>
                <div className="font-mono text-2xl">
                  {spentHref ? (
                    <Link
                      href={spentHref}
                      title="Open this period in Billing"
                      className="hover:text-primary hover:underline"
                    >
                      {formatMoney(spent, { fallbackUnit: budgetUnit })}
                    </Link>
                  ) : (
                    formatMoney(spent, { fallbackUnit: budgetUnit })
                  )}
                </div>
              </div>
              <div>
                <Label className="text-xs text-muted-foreground">
                  Reserved
                </Label>
                <div className="font-mono text-2xl">
                  {formatMoney(budget.reserved, { fallbackUnit: budgetUnit })}
                </div>
              </div>
              {pace && (
                <div>
                  <Label className="text-xs text-muted-foreground">
                    Spent per day
                  </Label>
                  <div className="font-mono text-sm">
                    {formatMoney(pace.perDay)}
                  </div>
                </div>
              )}
              <div>
                <Label className="text-xs text-muted-foreground">Cap</Label>
                <div className="font-mono text-2xl">
                  {capped
                    ? formatMoney(cap, { fallbackUnit: budgetUnit })
                    : "∞ unlimited"}
                </div>
              </div>
              <div>
                <Label className="text-xs text-muted-foreground">
                  Currency / Unit
                </Label>
                <div className="font-mono text-sm">{unitLabel(budgetUnit)}</div>
              </div>
              <div>
                <Label className="text-xs text-muted-foreground">
                  Period start
                </Label>
                <div className="font-mono text-sm text-muted-foreground">
                  <Timestamp ts={budget.periodStart} />
                </div>
              </div>
              <div>
                <Label className="text-xs text-muted-foreground">
                  Period end
                </Label>
                <div className="font-mono text-sm text-muted-foreground">
                  {budget.periodEnd ? (
                    <Timestamp ts={budget.periodEnd} />
                  ) : (
                    "open-ended"
                  )}
                </div>
              </div>
              {budget.periodEnd ? (
                <div>
                  <Label className="text-xs text-muted-foreground">
                    Period length
                  </Label>
                  <div className="font-mono text-sm text-muted-foreground">
                    <Duration from={budget.periodStart} to={budget.periodEnd} />
                  </div>
                </div>
              ) : null}
            </div>

            {capped && (
              <div>
                <div className="flex items-center justify-between text-xs text-muted-foreground">
                  <span>
                    {pct.toFixed(1)}% spent
                    {heldPct > 0 && `, ${heldPct.toFixed(1)}% held`}
                    {pace?.reachesCapOn &&
                      `. At this pace the cap is reached on ${formatDate(pace.reachesCapOn)}.`}
                  </span>
                  {overCap && (
                    <Badge variant="destructive">
                      <ExclamationTriangleIcon className="mr-1 size-3" />
                      cap reached
                    </Badge>
                  )}
                </div>
                <div className="mt-1 flex h-2 w-full overflow-hidden rounded bg-muted">
                  <div
                    className={cn(
                      "h-full transition-all",
                      STATUS_TONE[reading.tone].fill,
                    )}
                    style={{ width: `${pct}%` }}
                  />
                  <div
                    title="Held for requests in flight"
                    className={cn(
                      "h-full opacity-40 transition-all",
                      STATUS_TONE[reading.tone].fill,
                    )}
                    style={{ width: `${heldPct}%` }}
                  />
                </div>
              </div>
            )}
            {canSet && (
              <div className="flex flex-wrap items-center gap-3">
                <ClosePeriod
                  tenantId={tenantId}
                  budget={budget}
                  unsavedEdits={changed}
                  disabledReason={changesBlocked}
                  onConflict={fetchBudget}
                  onClosed={async (after) => {
                    keep(after);
                    // Edits made against the version just replaced are still
                    // good against the one that replaced it: only the spend
                    // moved. Made against an older one, they conflict.
                    if (
                      changed &&
                      after &&
                      seededFrom?.resourceVersion === budget.resourceVersion
                    ) {
                      setSeededFrom(after);
                    }
                    await fetchBudget();
                  }}
                />
                <p className={T.hint}>
                  Clears the spend and starts the next period, at billing close.
                </p>
              </div>
            )}
          </div>
        ) : budgetQuery.isError ? (
          <div className="flex items-start gap-3 text-sm">
            <BanknotesIcon className="mt-0.5 size-5 text-muted-foreground" />
            <div>
              <p className="font-medium">Budget unavailable.</p>
              <p className="text-muted-foreground">
                {errorMessage(budgetQuery.error)}
              </p>
              {nextStep(budgetQuery.error) && (
                <p className="text-muted-foreground">
                  {nextStep(budgetQuery.error)}
                </p>
              )}
              <Button
                size="sm"
                variant="outline"
                className="mt-2"
                onClick={refresh}
              >
                Retry
              </Button>
            </div>
          </div>
        ) : null}
      </Card>

      {/* Set form: the platform admin's alone. Anyone else reads the
          budget above and is told who sets it, rather than offered a form
          the server refuses. */}
      {!canSet ? (
        <Card className="p-6">
          <p className={T.helper}>
            The budget is set by a platform admin: the cap bounds what this
            tenant may spend.
          </p>
        </Card>
      ) : unread ? null : (
        <Card>
          <form onSubmit={handleSubmit} className="flex flex-col gap-4">
            {/* The heading says what the form does, so it stands while the
              budget loads; only the fields wait for it. */}
            <CardHeader>
              <CardTitle
                level={3}
                className="text-base font-medium"
                icon={BanknotesIcon}
              >
                Update budget
              </CardTitle>
              <p className="text-sm text-muted-foreground">
                A new cap applies from the next charge. The spend stays as it
                is.
              </p>
            </CardHeader>
            <CardContent>
              {/* Not shown until the first snapshot lands. Rendered early, it
              showed a new budget's defaults — Unlimited on, no cap — for a
              budget that had one, and a click on that toggle as the snapshot
              arrived flipped the loaded cap off. Earlier still, a value typed
              before the snapshot marked the form edited, which kept the
              snapshot and its version from seeding, so Apply sent version
              "0" and the server refused it as a conflict. */}
              {initialising ? (
                <div
                  aria-busy="true"
                  aria-label="Loading budget"
                  className="space-y-4"
                >
                  <Skeleton className="h-9 w-full" />
                </div>
              ) : (
                <fieldset className="space-y-4">
                  <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
                    <div className="space-y-1.5">
                      <Label htmlFor="max-budget">Max budget</Label>
                      <LimitInput
                        id="max-budget"
                        // Amounts are exact to the nano; a coarser step would have
                        // the browser refuse a finer one before handleSubmit sees it.
                        step="any"
                        placeholder="0 allows no spend"
                        value={form.maxBudget}
                        onChange={(maxBudget) => edit({ maxBudget })}
                        unlimited={form.unlimited}
                        onUnlimitedChange={(unlimited) => edit({ unlimited })}
                        aria-describedby="max-budget-note"
                        aria-invalid={capError ? true : undefined}
                      />
                      <p
                        id="max-budget-note"
                        className={cn(
                          T.hint,
                          capError && "text-destructive",
                          capBelowSpent && "text-warning",
                        )}
                      >
                        {capError ??
                          (capBelowSpent
                            ? "Below the amount already spent: new charges will be refused."
                            : "Unlimited counts the spend and refuses nothing; 0 refuses every charge.")}
                      </p>
                    </div>

                    <div className="space-y-1.5">
                      <Label htmlFor="unit-code">Currency / Unit</Label>
                      <Select
                        id="unit-code"
                        options={UNIT_OPTIONS}
                        value={shownUnit}
                        placeholder="Platform currency"
                        onChange={(unitCode) => edit({ unitCode })}
                        className="w-full"
                      />
                      <p className={T.hint}>
                        Units count what is metered with no money behind it.
                        Left alone, a new budget is in the platform&apos;s
                        currency
                        {platformCurrency ? ` (${platformCurrency})` : ""}.
                      </p>
                    </div>

                    <div className="space-y-1.5">
                      <Label htmlFor="period-end">Period close</Label>
                      <div className="flex items-center gap-1.5">
                        <Input
                          id="period-end"
                          type="date"
                          value={form.periodEnd}
                          onChange={(e) => edit({ periodEnd: e.target.value })}
                          aria-describedby="period-end-note"
                          className="min-w-0 flex-1"
                        />
                        <Button
                          type="button"
                          variant={form.periodEnd ? "outline" : "secondary"}
                          aria-pressed={!form.periodEnd}
                          onClick={() => edit({ periodEnd: "" })}
                        >
                          Open-ended
                        </Button>
                      </div>
                      <p id="period-end-note" className={T.hint}>
                        The day the period closes, in UTC. Blank: open-ended.
                      </p>
                    </div>
                  </div>

                  <div className="flex flex-wrap items-center justify-end gap-3">
                    <Confirmation shown={saved}>Saved</Confirmation>
                    {holdReason && !saved && (
                      <p id="budget-hold" className={T.hint}>
                        {holdReason}
                      </p>
                    )}
                    {changed && (
                      <Button
                        type="button"
                        variant="ghost"
                        disabled={submitting}
                        onClick={() => seed(budget)}
                      >
                        Reset
                      </Button>
                    )}
                    <Button
                      type="submit"
                      aria-describedby={holdReason ? "budget-hold" : undefined}
                      disabled={submitting || holdReason !== null}
                    >
                      {submitting ? (
                        "Updating…"
                      ) : (
                        <>
                          <CheckCircleIcon className="size-4" />
                          {notFound ? "Create budget" : "Apply changes"}
                        </>
                      )}
                    </Button>
                  </div>
                </fieldset>
              )}
            </CardContent>
          </form>
        </Card>
      )}

      {budget && (
        <TenantReservations
          tenant={tenant.slug || tenantId}
          tenantId={tenantId}
        />
      )}
    </div>
  );
}
