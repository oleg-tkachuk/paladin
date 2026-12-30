"use client";

import Link from "next/link";
import { useQuery } from "@tanstack/react-query";

import { Tooltip } from "@/components/ui/Tooltip";
import { canUseAdminPlane } from "@/constants/roles";
import { useAuth } from "@/context/AuthContext";
import { useStats } from "@/context/StatsContext";
import { platformHealthQuery } from "@/hooks/usePlatformHealth";
import { componentStatusLabel } from "@/lib/connect/system";
import {
  healthSummary,
  HEALTH_LABEL,
  HEALTH_TONE,
  type RoleStatus,
} from "@/lib/health";
import { SECTION } from "@/lib/navigation/sections";
import { STATUS_TONE, StatusTone } from "@/lib/ui/status";
import { FOCUS_RING } from "@/lib/ui/states";
import { cn } from "@/lib/utils";

/**
 * How often the top bar asks for the platform's health. Each read probes
 * every role, and this one runs on every page.
 */
export const PILL_HEALTH_POLL_MS = 60_000;

interface Pill {
  label: string;
  tone: StatusTone;
  detail: string;
}

const CHECKING: Pill = {
  label: "Checking",
  tone: StatusTone.Unknown,
  detail: "Waiting for the first health report",
};

/** Nothing reported trouble: the health could not be asked for. */
function unreachable(reason?: string): Pill {
  return {
    label: "Unreachable",
    tone: StatusTone.Unknown,
    detail: reason ? `Health unreachable: ${reason}` : "Health unreachable",
  };
}

const PILL_CLASS =
  "inline-flex h-8 items-center gap-1.5 rounded-full border border-border/70 bg-muted/30 px-2.5 text-xs font-medium pointer-coarse:h-11";

/**
 * How the platform is, on every page: every role's health for a user who may
 * read it, and a link to the page that explains it. Anyone else sees the IAM
 * role's own, named as such, since it is all they can ask.
 */
export function RealTimeStatus() {
  const { user } = useAuth();
  return canUseAdminPlane(user?.roles ?? []) ? <PlatformPill /> : <IamPill />;
}

function PlatformPill() {
  const { data, error } = useQuery({
    ...platformHealthQuery(),
    refetchInterval: PILL_HEALTH_POLL_MS,
  });
  let pill = CHECKING;
  if (error) {
    pill = unreachable(error.message);
  } else if (data) {
    const { rollup, roles, worst } = healthSummary(data);
    pill = {
      label: HEALTH_LABEL[rollup],
      tone: HEALTH_TONE[rollup],
      detail: worst
        ? `${worst.component.name} on ${worst.role} is ${HEALTH_LABEL[worst.component.status].toLowerCase()}`
        : `${roles} ${roles === 1 ? "role" : "roles"} reporting`,
    };
  }
  return (
    <Tooltip content={pill.detail}>
      <Link
        href={SECTION.health}
        aria-label={`Platform health: ${pill.label.toLowerCase()}`}
        className={cn(PILL_CLASS, "hover:bg-muted/60", FOCUS_RING)}
      >
        <PillFace pill={pill} />
      </Link>
    </Tooltip>
  );
}

function IamPill() {
  const { health, healthStatus, healthReason } = useStats();
  let pill = CHECKING;
  if (healthStatus === "unavailable") {
    pill = unreachable(healthReason);
  } else if (health) {
    const status = componentStatusLabel(
      health.status,
    ).toLowerCase() as RoleStatus;
    pill = {
      label: `IAM ${(HEALTH_LABEL[status] ?? HEALTH_LABEL.unknown).toLowerCase()}`,
      tone: HEALTH_TONE[status] ?? StatusTone.Unknown,
      detail: "The IAM role's health",
    };
  }
  return (
    <Tooltip content={pill.detail}>
      <span className={PILL_CLASS}>
        <PillFace pill={pill} />
      </span>
    </Tooltip>
  );
}

/** The state by its glyph, and its word where there is room for one. */
function PillFace({ pill }: { pill: Pill }) {
  const { icon: Icon, ink } = STATUS_TONE[pill.tone];
  return (
    <>
      <Icon aria-hidden className={cn("size-4 shrink-0", ink)} />
      <span className={cn("max-sm:sr-only", ink)}>{pill.label}</span>
    </>
  );
}
