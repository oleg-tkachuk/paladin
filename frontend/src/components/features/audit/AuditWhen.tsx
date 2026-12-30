"use client";

import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/Select";
import {
  AUDIT_SPANS,
  fromLocalInput,
  toLocalInput,
  type AuditSpan,
  type AuditWindow,
} from "@/lib/auditWindow";
import { formatDateTime } from "@/lib/format/locale";
import { T } from "@/lib/ui/typography";
import { cn } from "@/lib/utils";

/**
 * The time range the log is read over: a span back from now, or a start and
 * an end in the browser's own time. What it comes to is written out in the
 * zone the entries are, which the user may have set to another.
 */
export function AuditWhen({
  value,
  bounds,
  onChange,
}: {
  value: AuditWindow;
  bounds: { from: Date | null; to: Date | null };
  onChange: (next: AuditWindow) => void;
}) {
  const { from, to } = bounds;
  const reversed = from !== null && to !== null && from > to;
  return (
    <>
      <Select
        aria-label="When"
        value={value.span}
        onChange={(span) =>
          onChange(
            span === "custom"
              ? // Opens on the span it replaces, to be adjusted.
                { span, ...bounds }
              : { span: span as AuditSpan, from: null, to: null },
          )
        }
        options={[...AUDIT_SPANS]}
        className="w-40"
      />
      {value.span === "custom" ? (
        <div className="flex flex-wrap items-center gap-2">
          <Input
            type="datetime-local"
            aria-label="From"
            className="w-52"
            value={toLocalInput(value.from)}
            onChange={(e) =>
              onChange({ ...value, from: fromLocalInput(e.target.value) })
            }
          />
          <span className={T.hint}>to</span>
          <Input
            type="datetime-local"
            aria-label="To"
            className="w-52"
            value={toLocalInput(value.to)}
            onChange={(e) =>
              onChange({ ...value, to: fromLocalInput(e.target.value) })
            }
          />
        </div>
      ) : null}
      {from || to ? (
        <span className={cn(T.hint, reversed && "text-destructive")}>
          {reversed
            ? "The range ends before it starts."
            : [
                from ? `from ${formatDateTime(from)}` : "",
                to ? `until ${formatDateTime(to)}` : "",
              ]
                .filter(Boolean)
                .join(" ")}
        </span>
      ) : null}
    </>
  );
}
