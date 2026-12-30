"use client";

import { useState, type ReactNode } from "react";

import { Confirmation } from "@/components/ui/Confirmation";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { errorMessage } from "@/hooks/errorContract";
import { useConfirmation } from "@/hooks/useConfirmation";
import { T } from "@/lib/ui/typography";

/** What a switch's save came to: stored, or left as it was. */
export type PreferenceOutcome = "saved" | "unchanged";

/**
 * A preference saved the moment its switch moves, which says so beside the
 * switch, or why it was not.
 */
export function PreferenceSwitch({
  id,
  label,
  hint,
  note,
  checked,
  disabled = false,
  onChange,
}: {
  id: string;
  label: ReactNode;
  hint: string;
  /** What keeps the switch from doing what it says. */
  note?: string | null;
  checked: boolean;
  disabled?: boolean;
  onChange: (on: boolean) => Promise<PreferenceOutcome>;
}) {
  const { shown, confirm } = useConfirmation();
  const [failure, setFailure] = useState<string | null>(null);
  const change = async (on: boolean) => {
    setFailure(null);
    try {
      if ((await onChange(on)) === "saved") confirm();
    } catch (err) {
      setFailure(errorMessage(err, "the request failed"));
    }
  };
  return (
    <div className="flex items-start justify-between gap-4">
      <div className="space-y-1">
        <Label htmlFor={id}>{label}</Label>
        <p className={T.hint}>{hint}</p>
        {note ? (
          <p role="status" className="text-xs text-warning">
            {note}
          </p>
        ) : null}
        {failure ? (
          <p role="alert" className="text-xs text-destructive">
            Not saved: {failure}
          </p>
        ) : null}
      </div>
      <span className="flex shrink-0 items-center gap-2">
        {note ? null : <Confirmation shown={shown}>Saved</Confirmation>}
        <Switch
          id={id}
          checked={checked}
          disabled={disabled}
          onCheckedChange={(on) => void change(on)}
        />
      </span>
    </div>
  );
}
