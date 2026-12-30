"use client";

import type React from "react";

import {
  FOCUS_RING,
  SEGMENT,
  SEGMENT_ON,
  SEGMENT_TRACK,
} from "@/lib/ui/states";
import { cn } from "@/lib/utils";

export interface SegmentOption<V extends string> {
  value: V;
  label: string;
  /** Shown in the label's place, which stays as the name and the tooltip. */
  icon?: React.ElementType;
  /** How many the choice would show, set after the label. */
  count?: number;
  disabled?: boolean;
  /** Why it is disabled. */
  title?: string;
}

/**
 * A row of mutually exclusive choices, the chosen one raised off the track.
 * It looks as Tabs do, and never takes the accent's fill: that is the page's
 * main action, and a filter set in the same colour reads as a second one.
 */
export function Segmented<V extends string>({
  label,
  options,
  value,
  onChange,
}: {
  label: string;
  options: readonly SegmentOption<V>[];
  value: V;
  onChange: (v: V) => void;
}) {
  return (
    <div
      role="group"
      aria-label={label}
      className={cn(
        SEGMENT_TRACK,
        "inline-flex h-9 w-fit items-center pointer-coarse:h-13",
      )}
    >
      {options.map(({ icon: Icon, ...o }) => (
        <button
          key={o.value}
          type="button"
          aria-pressed={value === o.value}
          aria-label={Icon ? o.label : undefined}
          disabled={o.disabled}
          title={o.disabled ? o.title : Icon ? o.label : undefined}
          onClick={() => onChange(o.value)}
          className={cn(
            SEGMENT,
            FOCUS_RING,
            "disabled:cursor-not-allowed disabled:opacity-50",
            Icon && "px-2",
            value === o.value && SEGMENT_ON,
          )}
        >
          {Icon ? <Icon aria-hidden className="size-4" /> : o.label}
          {o.count === undefined ? null : (
            <>
              {" "}
              <span className="text-xs tabular-nums text-muted-foreground">
                {o.count}
              </span>
            </>
          )}
        </button>
      ))}
    </div>
  );
}
