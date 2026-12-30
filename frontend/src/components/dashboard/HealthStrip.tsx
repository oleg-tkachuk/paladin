"use client";

// The platform's health in one row: every role's, from the same read and the
// same counting as the health page, so the two cannot disagree.
import Link from "next/link";

import { Skeleton } from "@/components/ui/Skeleton";
import { StatusBar } from "@/components/ui/StatusBar";
import { platformHealthQuery } from "@/hooks/usePlatformHealth";
import { CheckState, Severity } from "@/lib/dashboard/checks";
import { formatCount } from "@/lib/format/locale";
import { componentSegments, healthSummary, HEALTH_LABEL } from "@/lib/health";
import { SECTION } from "@/lib/navigation/sections";
import { LINK_TARGET, TEXT_LINK } from "@/lib/ui/links";
import { T } from "@/lib/ui/typography";
import { cn } from "@/lib/utils";

import { useCheck, useHeld } from "./board";
import { ReadError } from "./ReadError";
import { checkState, useBoardQuery } from "./useBoardQuery";

const count = (n: number, one: string) =>
  `${formatCount(n)} ${n === 1 ? one : `${one}s`}`;

export function HealthStrip() {
  const latest = useBoardQuery(platformHealthQuery());
  // The health read is shared with the shell, which goes on polling it.
  const read = useHeld(latest, !latest.pending);
  const summary = read.data && healthSummary(read.data);
  const label = summary ? HEALTH_LABEL[summary.rollup] : "";
  const worst = summary?.worst;
  const shown = useCheck({
    id: "health",
    state: checkState(read, () =>
      summary?.rollup === "healthy" ? CheckState.Quiet : CheckState.Attention,
    ),
    label: worst
      ? `Platform ${label.toLowerCase()}: ${worst.component.name} on ${worst.role}`
      : `Platform ${label.toLowerCase()}`,
    href: SECTION.health,
    severity:
      summary?.rollup === "unhealthy" ? Severity.Fault : Severity.Notice,
    error: read.error,
    updatedAt: read.updatedAt,
  });
  return (
    <>
      {read.error && shown && (
        <ReadError
          what="Platform health"
          error={read.error}
          onRetry={read.retry}
          lastRead={read.updatedAt}
          nextStep="The admin role reads it for every other: check that role first."
        />
      )}
      {summary ? (
        <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
          <Link
            href={SECTION.health}
            className={cn(LINK_TARGET, TEXT_LINK, "text-sm")}
          >
            Platform {label.toLowerCase()}
          </Link>
          <span className={T.helper}>
            Every tenant&apos;s: {count(summary.roles, "role")},{" "}
            {count(summary.components.length, "check")}
          </span>
          <StatusBar
            segments={componentSegments(summary.components)}
            className="min-w-48 flex-1"
          />
          {worst && (
            <p className="w-full text-sm break-words">
              <span className="font-medium">
                {worst.component.name} on {worst.role}
              </span>{" "}
              is {HEALTH_LABEL[worst.component.status].toLowerCase()}
              {worst.component.message ? `: ${worst.component.message}` : ""}
            </p>
          )}
        </div>
      ) : read.pending ? (
        <Skeleton className="h-6 w-full" />
      ) : null}
    </>
  );
}
