"use client";

import { PAGE_NAME } from "@/lib/navigation/sections";
import { RefreshButton } from "@/components/ui/RefreshButton";
import { IconChip, IconTone } from "@/components/ui/IconChip";
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import {
  CheckCircleIcon,
  ChevronRightIcon,
  ExclamationTriangleIcon,
  MinusCircleIcon,
  XCircleIcon,
  ServerStackIcon,
  ShieldCheckIcon,
} from "@heroicons/react/24/outline";

import { PageHeader } from "@/components/layout/PageHeader";
import { useStats } from "@/context/StatsContext";
import { usePlatformHealth } from "@/hooks/usePlatformHealth";
import { useVisiblePolling } from "@/hooks/useVisiblePolling";
import { LiveToggle } from "@/components/ui/LiveToggle";
import { liveState } from "@/lib/live";

import { cn } from "@/lib/utils";
import { FOCUS_RING, STICKY_BELOW_TOPBAR_FROM_LG } from "@/lib/ui/states";
import { textParam, useUrlState } from "@/hooks/useUrlState";
import { STATUS_TONE, StatusTone } from "@/lib/ui/status";
import { StatusDot, StatusLabel } from "@/components/ui/StatusIcon";
import { StatusBar } from "@/components/ui/StatusBar";

import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/Card";
import { ListLoadError } from "@/components/ui/ListLoadError";
import { Badge } from "@/components/ui/badge";
import { Separator } from "@/components/ui/separator";
import { Skeleton } from "@/components/ui/Skeleton";
import { FactTable } from "@/components/ui/FactTable";
import { formatTime } from "@/lib/format/locale";
import { errorMessage, nextStep } from "@/hooks/errorContract";
import {
  componentSegments,
  countByStatus,
  HEALTH_LABEL,
  HEALTH_TONE,
  needsAttention,
  splitDatabase,
  type Component,
  type Finding,
  type ComponentStatus,
  type Control,
  type Detail,
  detailLines,
  detailMatrix,
  roleMatrix,
  selectedCard,
  rollupOf,
  type Snapshot,
} from "@/lib/health";

/** How often the health page asks again while Live. */
const HEALTH_POLL_MS = 15_000;

// Role render order. Operators read top-down; api/iam/admin first because
// they're the request paths. worker/mcp/dispatcher/ingest are
// background/auxiliary and land below the fold on narrow viewports.
// New roles default to alphabetical order at the bottom; pinning
// them here puts dispatcher and ingest near worker so the
// outbox/storage event-pipeline trio reads as a group.
const ROLE_ORDER = [
  "api",
  "iam",
  "admin",
  "worker",
  "dispatcher",
  "ingest",
  "mcp",
  "session",
] as const;

// ─── Status meta ────────────────────────────────────────────────────────────

type StateKey = ComponentStatus | "unknown";

// Each state's words, its tone in the shared status vocabulary (its ink and
// dot) and the chip its card title wears. Disabled is a pause an operator
// chose, not a fault.
const META: Record<
  StateKey,
  {
    label: string;
    icon: React.ElementType;
    status: StatusTone;
    tone: IconTone;
  }
> = {
  healthy: {
    label: HEALTH_LABEL.healthy,
    icon: CheckCircleIcon,
    status: HEALTH_TONE.healthy,
    tone: IconTone.Success,
  },
  degraded: {
    label: HEALTH_LABEL.degraded,
    icon: ExclamationTriangleIcon,
    status: HEALTH_TONE.degraded,
    tone: IconTone.Warning,
  },
  unhealthy: {
    label: HEALTH_LABEL.unhealthy,
    icon: XCircleIcon,
    status: HEALTH_TONE.unhealthy,
    tone: IconTone.Danger,
  },
  disabled: {
    label: HEALTH_LABEL.disabled,
    icon: MinusCircleIcon,
    status: HEALTH_TONE.disabled,
    tone: IconTone.Neutral,
  },
  unknown: {
    label: HEALTH_LABEL.unknown,
    icon: ShieldCheckIcon,
    status: HEALTH_TONE.unknown,
    tone: IconTone.Neutral,
  },
};

function StatusPill({ status }: { status: StateKey }) {
  const m = META[status];
  return <StatusLabel tone={m.status}>{m.label}</StatusLabel>;
}

// ─── Component row — one per dependency ─────────────────────────────────────
//
// Two-line shape:
//   line 1: dot • name • req-badge • status pill • latency
//   line 2: message — truncated to 1 line
//
// A message that does not fit its line (a timeout, a stack trace) gets a
// chevron that reveals the whole of it in a pre-formatted block; one that
// fits gets none. A disabled component has no row: it is never probed, and
// its card lists it on one "Off" line, why it is off in its tooltip.

// The badge of a component that can be switched off, and what switches it.
// A component with no switch (always_on) carries none.
const CONTROL_BADGE: Partial<
  Record<Control, { label: string; title: string }>
> = {
  config: { label: "config", title: "Switched by a configuration key" },
  database: {
    label: "db",
    title: "In use while something stored in the database uses it",
  },
};

function ComponentRow({ c }: { c: Component }) {
  const [open, setOpen] = useState(false);
  const m = META[c.status];
  const preview = useRef<HTMLParagraphElement>(null);
  const cutOff = useCutOff(preview, c.message);
  // A healthy component's details wait behind the toggle, so a card of
  // healthy rows stays one line each; one in trouble shows them at once.
  const hasDetails = !!c.details?.length;
  const healthy = c.status === "healthy";
  const showDetails = hasDetails && (open || !healthy);
  // Expanding is only offered when it reveals something: details held back,
  // or a message the preview cut off. A toggle that shows the same again is
  // noise.
  const expandable =
    (hasDetails && healthy) || (!!c.message && (cutOff || open));
  const control = c.control && CONTROL_BADGE[c.control];

  return (
    <div className="border-b border-border/40 py-2 last:border-b-0">
      <button
        type="button"
        onClick={() => expandable && setOpen((v) => !v)}
        aria-expanded={expandable ? open : undefined}
        className={cn(
          "flex w-full items-center justify-between gap-3 text-left",
          expandable ? "cursor-pointer hover:opacity-80" : "cursor-default",
        )}
      >
        <div className="flex min-w-0 items-center gap-2">
          <StatusDot tone={m.status} />
          <span
            className="truncate font-mono text-sm"
            title={control ? control.title : undefined}
          >
            {c.name}
          </span>
          {/* Nearly every component is required, so the exception is
              what is marked: one the role keeps serving without. */}
          {!c.critical && (
            <Badge
              variant="outline"
              title="The role keeps serving while it is down"
              className="shrink-0 px-1.5 py-0 font-normal text-muted-foreground"
            >
              optional
            </Badge>
          )}
        </div>
        <div className="flex shrink-0 items-center gap-2">
          <span
            className={cn("text-xs font-medium", STATUS_TONE[m.status].ink)}
            aria-label={`status: ${c.status}`}
          >
            {c.statusLabel ?? m.label}
          </span>
          <span className="font-mono text-xs tabular-nums text-muted-foreground">
            {c.latency_ms}ms
          </span>
          {expandable && (
            <ChevronRightIcon
              aria-hidden
              className={cn(
                "size-4 shrink-0 text-muted-foreground transition-transform",
                open && "rotate-90",
              )}
            />
          )}
        </div>
      </button>

      {c.message && !open && (
        // Collapsed preview: one line, truncated when it does not fit, with
        // the full text in the tooltip.
        <p
          ref={preview}
          className="mt-1 truncate text-xs text-muted-foreground"
          title={c.message}
        >
          {c.message}
        </p>
      )}

      {c.message && open && (
        // Expanded view: pre-formatted code block so timeouts /
        // multi-line stack traces wrap and stay readable. `whitespace-
        // pre-wrap` preserves newlines; `break-all` catches long
        // tokenless strings (DSNs, JWTs).
        <pre
          className={cn(
            "mt-2 overflow-x-auto rounded-md bg-muted/60 px-3 py-2 text-xs",
            "whitespace-pre-wrap break-all font-mono leading-relaxed",
          )}
        >
          {c.message}
        </pre>
      )}

      {showDetails && <DetailList details={c.details!} />}
    </div>
  );
}

// DetailList shows a component's details on their own lines, apart from the
// message: they are not an error, and folding them into the preview would
// offer to expand them. Groups that report the same facts — the worker's
// jobs — and details about several roles — each role's pool — are a table, so
// each fact lines up down a column; other details are a line per group.
function DetailList({ details }: { details: Detail[] }) {
  if (details.some((d) => d.role)) {
    return (
      <FactTable matrix={roleMatrix(details)} columnsMono className="mt-2" />
    );
  }
  const matrix = detailMatrix(details);
  if (matrix) return <FactTable matrix={matrix} className="mt-2" />;
  return (
    <dl className="mt-2 grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-sm">
      {detailLines(details).map((line) => (
        <div key={line.label} className="contents">
          <dt className="whitespace-nowrap text-muted-foreground first-letter:uppercase">
            {line.label}
          </dt>
          <dd className="flex flex-wrap gap-x-1.5">
            {line.facts.map((f, i) => (
              <span key={f.name || i} className="whitespace-nowrap">
                {i > 0 && (
                  <span aria-hidden className="pr-1.5 text-muted-foreground">
                    ·
                  </span>
                )}
                {f.name && (
                  <span className="text-muted-foreground">{f.name} </span>
                )}
                <span className="font-mono tabular-nums">{f.value}</span>
              </span>
            ))}
          </dd>
        </div>
      ))}
    </dl>
  );
}

// useCutOff is whether the one-line preview hides part of message: it runs
// past the line, or has more than one. Re-measured as the card resizes.
function useCutOff(
  ref: React.RefObject<HTMLElement | null>,
  message: string | undefined,
): boolean {
  const [cutOff, setCutOff] = useState(false);
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el || !message) return;
    const measure = () =>
      setCutOff(message.includes("\n") || el.scrollWidth > el.clientWidth);
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    return () => observer.disconnect();
  }, [ref, message]);
  return cutOff;
}

// The page below the summary: the roles' rail beside the chosen role's
// panel, which takes the rest of the width, so a role's rows and its details
// read across the page instead of down a narrow card. Below lg the rail is a
// row of its own above the panel, which keeps the page's whole width for the
// widest details (the worker's jobs). 15rem holds the widest rail entry, a
// role name with its dot and count. minmax(0, …) lets a column shrink below
// its content, so the rail's row scrolls rather than widening the page.
const ROLES_LAYOUT =
  "grid gap-3 grid-cols-[minmax(0,1fr)] lg:grid-cols-[15rem_minmax(0,1fr)] lg:items-start";

/** Which role's panel is open, in the address so it can be shared. */
const ROLE_PARAM = textParam("role");

// ─── Role rail and panel ────────────────────────────────────────────────────

// tally counts the healthy components among those probed: a disabled one is
// neither, so it is left out of both.
function tally(components: Component[]): { ok: number; total: number } {
  const probed = components.filter((c) => c.status !== "disabled");
  return {
    ok: probed.filter((c) => c.status === "healthy").length,
    total: probed.length,
  };
}

/**
 * Every role at a glance — its state and how many of its checks pass — and
 * the way to open one. A list down the side on a wide page, a row that
 * scrolls across below lg.
 */
function RoleRail({
  cards,
  selected,
  onSelect,
}: {
  cards: Snapshot[];
  selected: string;
  onSelect: (role: string) => void;
}) {
  // Below lg the rail scrolls across: bring the open role's entry into view,
  // as one the address opens may start past the edge.
  const current = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    current.current?.scrollIntoView?.({ block: "nearest", inline: "nearest" });
  }, [selected]);
  const healthy = cards.filter((s) => s.status === "healthy").length;
  return (
    <nav aria-label="Roles" className={STICKY_BELOW_TOPBAR_FROM_LG}>
      {/* Framed like the panel beside it, so the two read as one surface. */}
      <Card className="gap-0 py-0">
        <CardHeader className="flex flex-row items-center justify-between gap-2 px-4 py-3">
          <div className="flex items-center gap-2">
            <IconChip
              icon={ServerStackIcon}
              tone={IconTone.Neutral}
              size="md"
            />
            <CardTitle className="text-base">Roles</CardTitle>
          </div>
          <span
            className="font-mono text-xs tabular-nums text-muted-foreground"
            aria-label={`${healthy} of ${cards.length} roles healthy`}
          >
            {healthy}/{cards.length}
          </span>
        </CardHeader>
        <Separator />
        <CardContent className="p-2">
          <ul className="flex gap-1 overflow-x-auto pb-1 lg:flex-col lg:overflow-visible lg:pb-0">
            {cards.map((s) => {
              const m = META[s.status];
              const { ok, total } = tally(s.components);
              const isCurrent = s.role === selected;
              return (
                <li key={s.role} className="shrink-0">
                  <button
                    ref={isCurrent ? current : undefined}
                    type="button"
                    onClick={() => onSelect(s.role)}
                    aria-current={isCurrent ? "page" : undefined}
                    aria-label={`${s.role}: ${m.label}, ${ok} of ${total} checks healthy`}
                    className={cn(
                      "flex w-full items-center gap-2 whitespace-nowrap rounded-md border px-3 py-2 text-left",
                      FOCUS_RING,
                      isCurrent
                        ? "border-border bg-muted"
                        : "border-transparent hover:bg-muted/50",
                    )}
                  >
                    <StatusDot tone={m.status} />
                    <span className="font-mono text-sm">{s.role}</span>
                    <span className="ml-auto pl-3 font-mono text-xs tabular-nums text-muted-foreground">
                      {ok}/{total}
                    </span>
                  </button>
                </li>
              );
            })}
          </ul>
        </CardContent>
      </Card>
    </nav>
  );
}

function RoleCard({ snap }: { snap: Snapshot }) {
  const m = META[snap.status];
  const { ok, total } = tally(snap.components);
  const active = snap.components.filter((c) => c.status !== "disabled");
  const off = snap.components.filter((c) => c.status === "disabled");
  return (
    // gap-0 py-0: the header and the rows carry their own padding, and the
    // card's default gap stacked on it left a blank band under the header.
    <Card className="flex flex-col gap-0 py-0">
      <CardHeader className="flex flex-row items-center justify-between gap-2 px-4 py-3">
        <div className="flex items-center gap-2 min-w-0">
          <IconChip icon={m.icon} tone={m.tone} size="md" />
          <CardTitle className="font-mono text-base">{snap.role}</CardTitle>
        </div>
        <div className="flex items-center gap-2">
          <span className="font-mono text-xs tabular-nums text-muted-foreground">
            {ok}/{total}
          </span>
          <StatusPill status={snap.status} />
        </div>
      </CardHeader>
      <Separator />
      <CardContent className="flex-1 px-4 py-2">
        {snap.components.length === 0 ? (
          <p className="py-3 text-sm text-muted-foreground">
            No checks registered.
          </p>
        ) : (
          <div className="space-y-0">
            {active.map((c) => (
              <ComponentRow key={c.name} c={c} />
            ))}
          </div>
        )}
        {/* Switched off is the expected state of an unused feature: one
            muted line, each name's reason in its tooltip, rather than a row
            each that reads like a check. */}
        {off.length > 0 ? (
          <p className="border-t border-border/40 py-2 text-xs text-muted-foreground">
            <span className="mr-1.5">Off:</span>
            {off.map((c, i) => (
              <span key={c.name}>
                {i > 0 ? ", " : null}
                <span
                  className="font-mono"
                  title={[
                    c.message,
                    c.control && CONTROL_BADGE[c.control]?.title,
                  ]
                    .filter(Boolean)
                    .join(" — ")}
                >
                  {c.name}
                </span>
              </span>
            ))}
          </p>
        ) : null}
      </CardContent>
    </Card>
  );
}

// ─── Needs attention — every fault, ahead of the cards ──────────────────────

/**
 * The components that are down or slow, across every card, the worst first:
 * a fault is read here rather than found by scrolling through the cards.
 */
function AttentionCard({
  findings,
  onSelect,
}: {
  findings: Finding[];
  onSelect: (role: string) => void;
}) {
  return (
    <Card className="gap-0 border-warning/40 py-0">
      <CardHeader className="flex flex-row items-center gap-2 px-4 py-3">
        <IconChip
          icon={ExclamationTriangleIcon}
          tone={IconTone.Warning}
          size="md"
        />
        <CardTitle className="text-base">
          Needs attention{" "}
          <span className="font-mono text-sm text-muted-foreground">
            {findings.length}
          </span>
        </CardTitle>
      </CardHeader>
      <Separator />
      <CardContent className="px-4 py-1">
        <ul>
          {findings.map(({ role, component: c }) => {
            const m = META[c.status];
            return (
              <li
                key={`${role}/${c.name}`}
                className="flex items-start gap-2 border-b border-border/40 py-2 last:border-b-0"
              >
                <StatusDot tone={m.status} className="mt-1.5" />
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
                    <button
                      type="button"
                      onClick={() => onSelect(role)}
                      className={cn(
                        "rounded-sm font-mono text-sm hover:underline",
                        FOCUS_RING,
                      )}
                    >
                      <span className="text-muted-foreground">{role} ·</span>{" "}
                      {c.name}
                    </button>
                    {c.critical ? (
                      <Badge
                        variant="outline"
                        className="px-1.5 py-0 font-normal"
                      >
                        required
                      </Badge>
                    ) : null}
                    <span
                      className={cn(
                        "text-xs font-medium",
                        STATUS_TONE[m.status].ink,
                      )}
                    >
                      {c.statusLabel ?? m.label}
                    </span>
                  </div>
                  {c.message ? (
                    <p
                      className="truncate text-xs text-muted-foreground"
                      title={c.message}
                    >
                      {c.message}
                    </p>
                  ) : null}
                </div>
              </li>
            );
          })}
        </ul>
      </CardContent>
    </Card>
  );
}

/**
 * What is on screen is the last answer, not the current one: since when, why,
 * and what to do. Said above the states, which would otherwise read as now.
 */
function StaleNotice({ since, error }: { since: Date | null; error: Error }) {
  const step = nextStep(error);
  return (
    <div
      role="alert"
      className="flex items-start gap-2 rounded-md border border-warning/40 bg-warning/10 px-4 py-2.5 text-sm"
    >
      <ExclamationTriangleIcon
        aria-hidden
        className="mt-0.5 size-4 shrink-0 text-warning"
      />
      <p className="min-w-0 break-words">
        <span className="font-medium">
          Not refreshed{since ? ` since ${formatTime(since)}` : ""}:
        </span>{" "}
        {errorMessage(error)}
        {step ? ` ${step}` : null}
      </p>
    </div>
  );
}

// ─── Page ───────────────────────────────────────────────────────────────────

export default function HealthPage() {
  const { version } = useStats(); // version info from api role's GetVersion
  const {
    data,
    loading,
    error,
    syncedAt: lastSync,
    refresh,
  } = usePlatformHealth();

  // Auto-refresh every HEALTH_POLL_MS — short enough that a degrading dep
  // shows up quickly, long enough that the page isn't a hot loop. Paused
  // while the tab is hidden, or when Live is switched off.
  const [live, setLive] = useState(true);
  useVisiblePolling(refresh, HEALTH_POLL_MS, live);

  const orderedRoles = useMemo(() => {
    if (!data) return [];
    const byName = new Map(data.roles.map((r) => [r.role, r] as const));
    const out: Snapshot[] = [];
    for (const r of ROLE_ORDER) {
      const s = byName.get(r);
      if (s) {
        out.push(s);
        byName.delete(r);
      }
    }
    // Surface any unknown roles after the canonical four — the backend
    // may have grown a new role and we want to see it.
    for (const k of Array.from(byName.keys()).sort()) {
      out.push(byName.get(k)!);
    }
    return out;
  }, [data]);

  // The database card gathers what every role reported of the database;
  // each role card keeps one row saying whether that role reaches it.
  const { roles: roleCards, database } = useMemo(
    () => splitDatabase(orderedRoles),
    [orderedRoles],
  );
  const cards = useMemo(
    () => (database ? [database, ...roleCards] : roleCards),
    [database, roleCards],
  );

  const rollup = rollupOf(orderedRoles);
  const counts = countByStatus(cards.flatMap((s) => s.components));
  const probed = counts.healthy + counts.degraded + counts.unhealthy;
  const findings = useMemo(() => needsAttention(cards), [cards]);
  const [requested, setRequested] = useUrlState(ROLE_PARAM, "");
  const selected = selectedCard(cards, requested, findings);
  const panel = cards.find((s) => s.role === selected);

  const backendVersion = version?.version || "—";
  const backendCommit = version?.commit ? version.commit.slice(0, 10) : "—";
  // UI bundle's own version + commit, baked at build time via the
  // NEXT_PUBLIC_UI_* env vars next.config.ts plumbs in. Operators
  // care about both halves on /health: a stale browser tab against
  // a newer backend (or the inverse during a half-rolled deploy)
  // is the most common "why does the UI look weird" surface, and
  // the two values side-by-side answer it without checking
  // image tags in the cluster.
  const uiVersion = process.env.NEXT_PUBLIC_UI_VERSION || "local";
  const uiCommit =
    (process.env.NEXT_PUBLIC_UI_COMMIT || "").slice(0, 10) || "—";
  const lastSyncLabel = lastSync ? formatTime(lastSync) : "—";

  return (
    <div className="space-y-4">
      <PageHeader
        title={PAGE_NAME.health}
        description="Per-role component status across the control plane."
        showDefaultActions={false}
        actions={
          <>
            <LiveToggle
              state={liveState({ live, failing: error !== null })}
              onToggle={() => setLive((v) => !v)}
              intervalMs={HEALTH_POLL_MS}
            />
            <RefreshButton onClick={refresh} busy={loading} />
          </>
        }
      />

      {error && data ? <StaleNotice since={lastSync} error={error} /> : null}

      {/* ─── Top strip: rollup + counts + version. Single row, no padding
              waste. Replaces the previous grid of 6 cards. ─────────────── */}
      <Card>
        <CardContent className="flex flex-wrap items-center gap-x-6 gap-y-2 px-5 py-3">
          <div>
            <div className="text-xs uppercase tracking-wider text-muted-foreground">
              Status
            </div>
            <StatusPill status={rollup} />
          </div>
          <Separator orientation="vertical" className="h-8" />
          {/* Of the checks that run: a switched-off one is neither healthy
              nor failing, and the bar beside counts it apart. */}
          <div>
            <div className="text-xs uppercase tracking-wider text-muted-foreground">
              Healthy checks
            </div>
            <div className="font-mono text-base tabular-nums">
              {probed === 0 ? "—" : `${counts.healthy}/${probed}`}
            </div>
          </div>
          <div>
            <div className="text-xs uppercase tracking-wider text-muted-foreground">
              Roles
            </div>
            <div className="font-mono text-base tabular-nums">
              {orderedRoles.length}
            </div>
          </div>
          {/* How the components split by state, after Argo CD's status
              bar: a fault among many shows before the rollup turns. */}
          <StatusBar
            segments={componentSegments(cards.flatMap((s) => s.components))}
            className="w-64 max-w-full"
          />
          <Separator orientation="vertical" className="h-8" />
          {/* Backend + UI build-info as two stacked label/value pairs.
              Stacked rather than four side-by-side cells so the
              relationship "this is the backend" / "this is the UI"
              reads vertically and a skew jumps out at a glance. */}
          <div className="flex flex-col gap-0.5 text-xs">
            <div className="flex items-center gap-2">
              <span className="w-14 uppercase tracking-wider text-muted-foreground">
                backend
              </span>
              <span className="font-mono">{backendVersion}</span>
              <span className="text-muted-foreground">·</span>
              <span className="font-mono text-muted-foreground">
                {backendCommit}
              </span>
            </div>
            <div className="flex items-center gap-2">
              <span className="w-14 uppercase tracking-wider text-muted-foreground">
                ui
              </span>
              <span className="font-mono">{uiVersion}</span>
              <span className="text-muted-foreground">·</span>
              <span className="font-mono text-muted-foreground">
                {uiCommit}
              </span>
            </div>
          </div>
          <div className="ml-auto text-right">
            <div className="text-xs uppercase tracking-wider text-muted-foreground">
              Last sync
            </div>
            <div className="font-mono text-base">{lastSyncLabel}</div>
          </div>
        </CardContent>
      </Card>

      {findings.length > 0 ? (
        <AttentionCard findings={findings} onSelect={setRequested} />
      ) : null}

      {/* ─── The roles' rail beside the chosen role's panel (ROLES_LAYOUT). */}
      {!data && error ? (
        <Card>
          <CardContent className="py-10">
            <ListLoadError
              what="Role health"
              reason={errorMessage(error)}
              error={error}
              onRetry={() => void refresh()}
            />
          </CardContent>
        </Card>
      ) : !data ? (
        <div className={ROLES_LAYOUT}>
          <Skeleton className="h-60 rounded-xl" />
          <Skeleton className="h-60 rounded-xl" />
        </div>
      ) : orderedRoles.length === 0 ? (
        <Card>
          <CardContent className="py-10 text-center text-sm text-muted-foreground">
            No roles reported. The admin role reads the roles named in
            admin.health.roles.
          </CardContent>
        </Card>
      ) : (
        <div className={ROLES_LAYOUT}>
          <RoleRail cards={cards} selected={selected} onSelect={setRequested} />
          {panel ? <RoleCard key={panel.role} snap={panel} /> : null}
        </div>
      )}
    </div>
  );
}
