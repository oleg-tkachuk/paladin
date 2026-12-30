"use client";

// The dashboard's first line: what every check adds up to, how fresh that
// is, the platform's health, and each check by name.
import Link from "next/link";

import { Card, CardContent } from "@/components/ui/Card";
import { Skeleton } from "@/components/ui/Skeleton";
import {
  checkAnchor,
  notCheckedLabel,
  Severity,
  spokenVerdict,
  type Check,
} from "@/lib/dashboard/checks";
import { formatTime } from "@/lib/format/locale";
import { STATUS_TONE, StatusTone } from "@/lib/ui/status";
import { LINK_TARGET, TEXT_LINK } from "@/lib/ui/links";
import { T } from "@/lib/ui/typography";
import { cn } from "@/lib/utils";

import { useVerdict } from "./board";
import { HealthStrip } from "./HealthStrip";

export function StatusLine() {
  const verdict = useVerdict();
  const { ink, icon: Icon } = STATUS_TONE[verdict.tone];
  // Health has a strip of its own under the headline.
  const listed = (checks: Check[]) => checks.filter((c) => c.id !== "health");
  return (
    <Card className="py-3">
      <CardContent className="space-y-2">
        {/* Always mounted, and only words: a region added with its text, or
            holding links, is announced late or not at all. */}
        <p role="status" className="sr-only">
          {spokenVerdict(verdict)}
        </p>
        <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1">
          <p className="flex flex-wrap items-center gap-x-2">
            <Icon aria-hidden className={cn("size-6 shrink-0", ink)} />
            <span className={cn("text-xl font-semibold", ink)}>
              {verdict.text}
            </span>
            {verdict.coverage && (
              <span className={T.helper}>{verdict.coverage}</span>
            )}
          </p>
          {verdict.asOf !== null && (
            <p className={cn(T.hint, "tabular-nums")}>
              As of {formatTime(new Date(verdict.asOf))}
            </p>
          )}
        </div>
        <HealthStrip />
        {verdict.loading ? (
          <Skeleton className="h-6 w-full max-w-xl" />
        ) : (
          <ul className="flex flex-wrap items-center gap-x-5 gap-y-1 pointer-coarse:gap-y-0">
            <CheckLinks
              checks={listed(verdict.attention)}
              tone={(c) =>
                c.severity === Severity.Fault
                  ? StatusTone.Danger
                  : StatusTone.Warning
              }
              label={(c) => (c.stale ? `${c.label} when last read` : c.label)}
              href={(c) => `#${checkAnchor(c.id)}`}
            />
            <CheckLinks
              checks={listed(verdict.unreadable)}
              tone={() => StatusTone.Unknown}
              href={(c) =>
                verdict.shared?.checks.includes(c)
                  ? `#${verdict.shared.anchor}`
                  : `#${checkAnchor(c.id)}`
              }
              label={(c) => notCheckedLabel(c.id)}
            />
            <CheckLinks
              checks={listed(verdict.quiet)}
              tone={() => StatusTone.Success}
            />
            {/* Nothing to check is not a check passed: no mark. */}
            <CheckLinks checks={listed(verdict.notApplicable)} />
          </ul>
        )}
      </CardContent>
    </Card>
  );
}

function CheckLinks({
  checks,
  tone,
  label = (c) => c.label,
  href = (c) => c.href,
}: {
  checks: Check[];
  tone?: (check: Check) => StatusTone;
  label?: (check: Check) => string;
  /** Its page, or its card further down when it has one. */
  href?: (check: Check) => string;
}) {
  return checks.map((c) => {
    const mark = tone && STATUS_TONE[tone(c)];
    return (
      <li key={c.id} className="flex items-center gap-1.5 text-sm">
        {mark && (
          <mark.icon aria-hidden className={cn("size-4 shrink-0", mark.ink)} />
        )}
        <Link href={href(c)} className={cn(LINK_TARGET, TEXT_LINK)}>
          {label(c)}
        </Link>
      </li>
    );
  });
}
