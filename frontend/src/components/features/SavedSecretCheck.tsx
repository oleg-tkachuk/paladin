"use client";

import { useEffect, useRef } from "react";

import { Checkbox } from "@/components/ui/checkbox";
import { cn } from "@/lib/utils";

/** Said when a dialog showing a secret once is closed before it is saved. */
export const SAVE_FIRST = "Confirm you have saved it first.";

/**
 * The box a dialog showing a secret once waits for. A close refused before it
 * is ticked marks the box, moves to it and says why the dialog stayed.
 */
export function SavedSecretCheck({
  label,
  checked,
  onChange,
  refusals,
}: {
  label: string;
  checked: boolean;
  onChange: (checked: boolean) => void;
  /** How many closes were refused; each one moves the focus here again. */
  refusals: number;
}) {
  const box = useRef<HTMLButtonElement>(null);
  const refused = refusals > 0 && !checked;
  useEffect(() => {
    if (refusals > 0) box.current?.focus();
  }, [refusals]);
  return (
    <div
      className={cn(
        "space-y-1 rounded-md",
        refused && "border border-warning/40 bg-warning/10 p-3",
      )}
    >
      <label className="flex cursor-pointer items-center gap-2 text-sm">
        <Checkbox
          ref={box}
          checked={checked}
          onCheckedChange={(v) => onChange(v === true)}
        />
        <span>{label}</span>
      </label>
      {refused ? (
        <p role="alert" className="text-xs text-warning">
          {SAVE_FIRST}
        </p>
      ) : null}
    </div>
  );
}
