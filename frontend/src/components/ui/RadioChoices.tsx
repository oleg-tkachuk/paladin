"use client";

import { useId } from "react";

import { CHECKED_OPTION } from "@/lib/ui/states";
import { cn } from "@/lib/utils";

/** One answer of a RadioChoices, with what choosing it means. */
export interface RadioChoice<V extends string> {
  value: V;
  label: string;
  hint: string;
}

/**
 * A question of a form with two or three answers, each saying what it means.
 * It may open with none chosen, where a default would decide for the reader.
 */
export function RadioChoices<V extends string>({
  legend,
  choices,
  value,
  onChange,
}: {
  legend: string;
  choices: readonly RadioChoice<V>[];
  /** Null while nothing is chosen. */
  value: V | null;
  onChange: (v: V) => void;
}) {
  const name = useId();
  return (
    <fieldset className="space-y-1.5">
      <legend className="text-sm font-medium">{legend}</legend>
      <div className="grid gap-2 sm:grid-cols-2">
        {choices.map((c) => {
          const id = `${name}-${c.value}`;
          const hintId = `${id}-hint`;
          return (
            <label
              key={c.value}
              htmlFor={id}
              className={cn(
                "flex cursor-pointer items-start gap-2 rounded-md border px-3 py-2",
                CHECKED_OPTION,
              )}
            >
              <input
                type="radio"
                id={id}
                name={name}
                className="mt-0.5 size-4 shrink-0 accent-primary"
                checked={value === c.value}
                onChange={() => onChange(c.value)}
                aria-label={c.label}
                aria-describedby={hintId}
              />
              <span className="min-w-0 space-y-0.5">
                <span className="block text-sm">{c.label}</span>
                <span
                  id={hintId}
                  className="block text-xs text-muted-foreground"
                >
                  {c.hint}
                </span>
              </span>
            </label>
          );
        })}
      </div>
    </fieldset>
  );
}
