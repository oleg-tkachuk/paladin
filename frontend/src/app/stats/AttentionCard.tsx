"use client";

// The counts that want action, ahead of the inventory: each opens the list or
// the tenants behind it. A count nothing on the platform can list is not
// here; it stays a plain number in its own panel.

import type React from "react";
import Link from "next/link";
import { ExclamationTriangleIcon } from "@heroicons/react/24/outline";

import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/Card";
import { HelpTip } from "@/components/ui/HelpTip";
import { IconChip } from "@/components/ui/IconChip";
import { Separator } from "@/components/ui/separator";
import {
  PlatformStatsSignal,
  type GetPlatformStatsResponse,
} from "@/gen/paladin/admin/v1/system_service_pb";
import { formatCount } from "@/lib/format/locale";
import type { HelpTopic } from "@/lib/help";
import { FOCUS_RING } from "@/lib/ui/states";
import { T } from "@/lib/ui/typography";
import { cn } from "@/lib/utils";

import { SignalTenantsSheet, type TenantTab } from "./SignalTenantsSheet";

interface Signal {
  label: string;
  /** Undefined while its source does not answer. */
  count: bigint | undefined;
  accent: string;
  help?: HelpTopic;
  /** The filtered list behind the count, or the sheet of its tenants. */
  to: { href: string } | { signal: PlatformStatsSignal; tab: TenantTab };
}

const WARNING = "text-warning";
const DANGER = "text-destructive";

function signals(data: GetPlatformStatsResponse): Signal[] {
  const rls = data.rls?.available ? data.rls : undefined;
  return [
    {
      label: "Quotas at / over limit",
      count: rls?.quotas?.atLimit,
      accent: DANGER,
      help: "quota",
      to: { signal: PlatformStatsSignal.QUOTA_AT_LIMIT, tab: "quotas" },
    },
    {
      label: "Quotas near limit (≥90%)",
      count: rls?.quotas?.nearLimit,
      accent: WARNING,
      to: { signal: PlatformStatsSignal.QUOTA_NEAR_LIMIT, tab: "quotas" },
    },
    {
      label: "Capabilities expiring < 24h",
      count: rls?.capabilities?.expiringSoon,
      accent: WARNING,
      to: {
        signal: PlatformStatsSignal.CAPABILITIES_EXPIRING,
        tab: "capabilities",
      },
    },
    {
      label: "M2M tokens expiring < 7d",
      count: rls?.apiTokens?.expiringSoon,
      accent: WARNING,
      to: {
        signal: PlatformStatsSignal.API_TOKENS_EXPIRING,
        tab: "m2m-tokens",
      },
    },
    {
      label: "M2M tokens never used",
      count: rls?.apiTokens?.neverUsed,
      accent: WARNING,
      to: {
        signal: PlatformStatsSignal.API_TOKENS_NEVER_USED,
        tab: "m2m-tokens",
      },
    },
    {
      label: "Event subscriptions disabled",
      count: rls?.subscriptions?.disabled,
      accent: WARNING,
      to: {
        signal: PlatformStatsSignal.SUBSCRIPTIONS_DISABLED,
        tab: "event-subscriptions",
      },
    },
    {
      label: "Tenants with no default binding",
      count: data.tenants?.withoutDefaultBinding,
      accent: WARNING,
      help: "defaultBinding",
      to: { href: "/tenants?bucket=none" },
    },
    {
      label: "Collections with no bucket",
      count: data.collections?.unbound,
      accent: WARNING,
      help: "unboundCollection",
      to: { href: "/collections?bucket=none" },
    },
    {
      label: "Backends disabled",
      count: data.backends?.disabled,
      accent: WARNING,
      to: { href: "/storage-backends?state=disabled" },
    },
    {
      label: "Backends read-only (draining)",
      count: data.backends?.readOnly,
      accent: WARNING,
      to: { href: "/storage-backends?state=draining" },
    },
    {
      label: "Backends in maintenance",
      count: data.backends?.maintenance,
      accent: WARNING,
      to: { href: "/storage-backends?state=maintenance" },
    },
  ];
}

function SignalLine({ signal: s }: { signal: Signal }) {
  const line = (
    <span className="flex items-baseline justify-between gap-3 py-1.5">
      <span className={T.body}>{s.label}</span>
      <span className={cn("shrink-0 font-mono text-sm tabular-nums", s.accent)}>
        {formatCount(s.count ?? 0n)}
      </span>
    </span>
  );
  return (
    <li className="flex items-center gap-2">
      <div className="min-w-0 flex-1">
        {"href" in s.to ? (
          <Link
            href={s.to.href}
            className={cn(
              "block rounded-sm underline-offset-4 hover:underline",
              FOCUS_RING,
            )}
          >
            {line}
          </Link>
        ) : (
          <SignalTenantsSheet
            signal={s.to.signal}
            title={s.label}
            tab={s.to.tab}
            count={s.count}
          >
            {line}
          </SignalTenantsSheet>
        )}
      </div>
      {s.help ? <HelpTip topic={s.help} /> : null}
    </li>
  );
}

const lowerFirst = (s: string) => s.charAt(0).toLowerCase() + s.slice(1);

/** One muted line under the signals. */
function Footnote({ children }: { children: React.ReactNode }) {
  return <p className={cn(T.hint, "pt-2")}>{children}</p>;
}

export function AttentionCard({ data }: { data: GetPlatformStatsResponse }) {
  const all = signals(data);
  const raised = all.filter((s) => s.count !== undefined && s.count > 0n);
  const clear = all.filter((s) => s.count === 0n);
  return (
    <Card className="gap-0 py-0">
      <CardHeader className="flex flex-row items-center gap-2 px-4 py-2.5">
        <IconChip icon={ExclamationTriangleIcon} size="md" />
        <CardTitle className={T.cardTitleProse}>Needs a look</CardTitle>
      </CardHeader>
      <Separator />
      <CardContent className="px-4 py-3">
        {raised.length > 0 ? (
          <ul className="grid gap-x-8 md:grid-cols-2">
            {raised.map((s) => (
              <SignalLine key={s.label} signal={s} />
            ))}
          </ul>
        ) : (
          <p className={T.body}>Nothing counted here needs a look.</p>
        )}
        {clear.length > 0 ? (
          <Footnote>
            None: {clear.map((s) => lowerFirst(s.label)).join(", ")}.
          </Footnote>
        ) : null}
        {data.rls?.available ? null : (
          <Footnote>
            Quotas, capabilities, M2M tokens and event subscriptions are not
            counted while the census is unavailable.
          </Footnote>
        )}
      </CardContent>
    </Card>
  );
}
