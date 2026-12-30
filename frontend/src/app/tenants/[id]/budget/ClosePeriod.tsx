"use client";

// Closing a budget's period: its spend is set back to nothing and the next
// period starts now. An action of its own, apart from the form, so changing a
// cap never clears a spend and clearing a spend never writes a half-typed cap.
import { useState } from "react";
import { Code, ConnectError } from "@connectrpc/connect";
import { timestampDate } from "@bufbuild/protobuf/wkt";

import { Timestamp } from "@/components/Timestamp";
import { Button } from "@/components/ui/button";
import { ConfirmModal } from "@/components/ui/ConfirmModal";
import type { TenantBudget } from "@/gen/paladin/admin/v1/tenant_budget_service_pb";
import { tenantBudgetClient } from "@/lib/connect/client";
import { budgetUnit } from "@/lib/format/budgetCeiling";
import { formatMoney, moneyToNanos, unitOf } from "@/lib/format/money";

const CHANGED =
  "The budget changed while this was open. The figures are now the current ones: check them, then close the period.";

export function ClosePeriod({
  tenantId,
  budget,
  unsavedEdits,
  disabledReason,
  onClosed,
  onConflict,
}: {
  tenantId: string;
  /** The stored budget: its figures are shown, its cap and dates are kept. */
  budget: TenantBudget;
  /** The form holds edits, which closing the period does not save. */
  unsavedEdits: boolean;
  disabledReason: string | null;
  /** The period closed; with the budget as the server left it. */
  onClosed: (after: TenantBudget | undefined) => Promise<void>;
  /** Reads the budget again after somebody else changed it. */
  onConflict: () => Promise<unknown>;
}) {
  const [open, setOpen] = useState(false);
  const [changed, setChanged] = useState(false);
  const unit = budgetUnit(budget.budgetCeiling) || unitOf(budget.spent);
  const held = moneyToNanos(budget.reserved) > 0n;
  const end = budget.periodEnd;
  // Judged when the dialog opens, which is when it is read.
  const [openedAt, setOpenedAt] = useState(0);
  const endPassed =
    end !== undefined && timestampDate(end).getTime() < openedAt;

  const close = async () => {
    try {
      const res = await tenantBudgetClient.setTenantBudget({
        tenantId,
        // A write replaces the cap and the close date, so both are sent as
        // they are stored, at the version they were read at.
        budgetCeiling: budget.budgetCeiling,
        periodEnd: budget.periodEnd,
        resourceVersion: budget.resourceVersion,
        resetSpend: true,
      });
      await onClosed(res.budget);
    } catch (err) {
      if (!(err instanceof ConnectError) || err.code !== Code.Aborted) {
        throw err;
      }
      await onConflict();
      setChanged(true);
      throw new Error(CHANGED);
    }
  };

  return (
    <>
      <Button
        variant="outline"
        size="sm"
        title={disabledReason ?? undefined}
        disabled={disabledReason !== null}
        onClick={() => {
          setChanged(false);
          setOpenedAt(Date.now());
          setOpen(true);
        }}
      >
        Close period…
      </Button>
      <ConfirmModal
        isOpen={open}
        onClose={() => setOpen(false)}
        onConfirm={close}
        type="danger"
        title="Close this period?"
        message={
          <>
            Clears{" "}
            <span className="font-medium text-foreground">
              {formatMoney(budget.spent, { fallbackUnit: unit })}
            </span>{" "}
            of spend counted since <Timestamp ts={budget.periodStart} />. A new
            period starts now, with nothing spent. This cannot be undone.
          </>
        }
        warning={changed ? CHANGED : undefined}
        confirmText="Close period"
        busyText="Closing period…"
      >
        <ul className="list-inside list-disc space-y-1 text-left text-xs text-muted-foreground">
          <li>The cap stays as it is, and so does the billing history.</li>
          {held && (
            <li>
              Open holds of{" "}
              {formatMoney(budget.reserved, { fallbackUnit: unit })} stay, and
              count in the new period.
            </li>
          )}
          {end && (
            <li>
              The close date stays <Timestamp ts={end} />
              {endPassed
                ? ", which has passed. Set the new period's own afterwards."
                : "."}
            </li>
          )}
          {unsavedEdits && (
            <li>Your unsaved changes in the form are not saved by this.</li>
          )}
        </ul>
      </ConfirmModal>
    </>
  );
}
