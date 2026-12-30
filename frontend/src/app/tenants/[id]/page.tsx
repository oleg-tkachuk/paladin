"use client";

// Tenant Overview — landing page for /tenants/<id>.
//
// Composition:
//   - Status panel: health (frozen or active), quota by its fullest cap,
//     budget, the last change and the policy layers, after Argo CD's
//     application status panel.
//   - Identity (slug + tenant_id + storage layout).
//   - Counts: buckets it may bind to (owned or granted, ADR-0032),
//     collections provisioned. Each tile
//     links into the matching tab so the number doubles as a CTA.
//   - Recent activity: the newest changes scoped to this tenant, link out to
//     the full Audit tab.
//
// Each block fetches independently and renders best-effort — a budget
// RPC failure shouldn't blank the audit feed and vice versa. Counts
// and audit reuse cross-tenant List RPCs with a tenant filter applied
// client-side (buckets) or server-side (collections via parent,
// audit via filter expression).

import { IconTone } from "@/components/ui/IconChip";
import { useEffect, useState } from "react";
import Link from "next/link";
import { Code, ConnectError } from "@connectrpc/connect";
import { useQuery, type UseQueryResult } from "@tanstack/react-query";
import { useSearchParams } from "next/navigation";
import {
  ArchiveBoxIcon,
  FolderIcon,
  ArrowLeftIcon,
  ArrowRightIcon,
  ClipboardDocumentListIcon,
  BuildingOffice2Icon,
  BanknotesIcon,
  CommandLineIcon,
  KeyIcon,
  ShieldCheckIcon,
} from "@heroicons/react/24/outline";

import { IdentityField } from "@/components/IdentityField";
import { RelativeTime } from "@/components/RelativeTime";

import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/Card";
import { StatusPanel, type StatusCardSpec } from "@/components/ui/StatusPanel";
import { StorageMigrationCard } from "./StorageMigrationCard";
import { Skeleton } from "@/components/ui/Skeleton";
import { Badge } from "@/components/ui/badge";
import { cn } from "@/lib/utils";
import { T } from "@/lib/ui/typography";

import { bucketClient, tenantBudgetClient } from "@/lib/connect/client";
import { listAllCollections } from "@/lib/listAllCollections";
import { MAX_LIST_PAGES } from "@/hooks/useBuckets";
import { notFoundIsAnswer } from "@/lib/connect/expected";
import type { TenantBudget } from "@/gen/paladin/admin/v1/tenant_budget_service_pb";
import type { AuditLogEntry } from "@/gen/paladin/admin/v1/types_pb";
import { API_PAGE_SIZE_MAX } from "@/constants";

import { useTenant } from "./tenant-context";

import { ActorName } from "@/components/features/audit/ActorName";
import { plainAction } from "@/lib/history";
import {
  effectivePolicyQuery,
  tenantDetailQuery,
  tenantQuotaQuery,
} from "@/lib/queries/details";
import {
  budgetStanding,
  policyStanding,
  quotaStanding,
  tenantHealth,
} from "@/lib/resourceStatus";
import { StatusTone } from "@/lib/ui/status";
import { formatCount } from "@/lib/format/locale";
import { errorMessage } from "@/hooks/errorContract";
import { FOCUS_RING } from "@/lib/ui/states";
import { LINK_TARGET } from "@/lib/ui/links";
import {
  auditEntryHref,
  m2mTokensHref,
  tenantBudgetHref,
  tenantHref,
} from "@/lib/navigation/hrefs";
import { policyEditorHref } from "@/lib/policyTarget";
import { canManageTenantBudgets } from "@/constants/roles";
import { useAuth } from "@/context/AuthContext";
import { DropdownMenuItem } from "@/components/ui/dropdown-menu";
import { HelpTip } from "@/components/ui/HelpTip";
import { ListLoadError } from "@/components/ui/ListLoadError";
import { RowMenu } from "@/components/ui/RowMenu";
import { resourceInTenant } from "@/components/features/audit/resource";
import { readRecentChanges, type RecentChanges } from "./recentChanges";

// IdentityCard renders what identifies the tenant beside its name, which
// heads the page: slug as the immutable handle (operator-friendly), tenant_id as the
// immutable canonical UUID (audit / debug). Lock icons mark immutable
// fields; copy buttons sit beside slug + UUID since those are what
// operators paste into shells, configs, and Cedar policies.
// StorageBreadcrumb reads ?from=storage&backend=X&bucket=Y from the
// URL. When present it renders a small "← Back to bucket Y on X"
// link so an operator who drilled in from /storage-backends/.../
// buckets/Y/ doesn't lose the trail.
function StorageBreadcrumb() {
  const params = useSearchParams();
  if (params.get("from") !== "storage") return null;
  const backend = params.get("backend") || "";
  const bucket = params.get("bucket") || "";
  if (!backend || !bucket) return null;
  return (
    <div className="-mt-2 flex items-center gap-2 text-xs text-muted-foreground">
      <Link
        href={`/storage-backends/${encodeURIComponent(backend)}/buckets/${encodeURIComponent(bucket)}`}
        className="inline-flex items-center gap-1.5 rounded-md border border-border bg-muted/40 px-2 py-1 hover:bg-muted hover:text-foreground"
      >
        <ArrowLeftIcon className="size-3" />
        Back to bucket <span className="font-mono">{bucket}</span> on{" "}
        <span className="font-mono">{backend}</span>
      </Link>
    </div>
  );
}

/** What is done to a tenant most, each on the page that does it. */
function TenantActions({
  tenant,
}: {
  tenant: { tenantId: string; slug: string };
}) {
  const { user } = useAuth();
  const actions = [
    {
      label: "Issue capability",
      href: `${tenantHref(tenant.slug)}/capabilities`,
      icon: KeyIcon,
    },
    {
      label: "New M2M token",
      href: m2mTokensHref(tenant.slug),
      icon: CommandLineIcon,
    },
    {
      label: "Edit policy",
      href: policyEditorHref(`tenants/${tenant.tenantId}`),
      icon: ShieldCheckIcon,
    },
    ...(canManageTenantBudgets(user?.roles ?? [])
      ? [
          {
            label: "Set budget",
            href: tenantBudgetHref(tenant.slug),
            icon: BanknotesIcon,
          },
        ]
      : []),
  ];
  return (
    <RowMenu label={`Actions for ${tenant.slug}`} variant="outline">
      {actions.map(({ label, href, icon: Icon }) => (
        <DropdownMenuItem key={label} asChild>
          <Link href={href}>
            <Icon className="size-4" />
            {label}
          </Link>
        </DropdownMenuItem>
      ))}
    </RowMenu>
  );
}

function IdentityCard({
  tenant,
}: {
  tenant: {
    tenantId: string;
    slug: string;
    storageLayout: string;
  };
}) {
  return (
    <Card>
      <CardHeader className="flex flex-row items-center justify-between pb-3">
        <CardTitle className="text-base" icon={BuildingOffice2Icon}>
          Identity
        </CardTitle>
        <TenantActions tenant={tenant} />
      </CardHeader>
      <CardContent className="space-y-2 pt-0">
        <IdentityField label="slug" value={tenant.slug} immutable />
        <IdentityField label="id" value={tenant.tenantId} immutable truncate />
        <div className="flex items-center gap-1">
          <IdentityField
            label="storage"
            value={tenant.storageLayout || "shared"}
            immutable
            className="min-w-0 flex-1"
          />
          <HelpTip topic="bucketLayout" />
        </div>
      </CardContent>
    </Card>
  );
}

export default function TenantOverviewPage() {
  const tenant = useTenant();

  // ── counts (buckets, collections) ──────────────────────────────
  const [bucketCount, setBucketCount] = useState<TileCount>(COUNTING);
  const [okCount, setOkCount] = useState<TileCount>(COUNTING);

  useEffect(() => {
    let cancelled = false;
    (async () => {
      try {
        // The same set the Buckets tab lists: owned plus granted
        // (ListAccessibleBuckets, ADR-0032), so the tile's number is the
        // length of the list it links to.
        // Every page: the Buckets tab reads them all.
        let n = 0;
        let token = "";
        let pages = 0;
        do {
          const res = await bucketClient.listAccessibleBuckets({
            tenant: `tenants/${tenant.tenantId}`,
            page: { pageSize: API_PAGE_SIZE_MAX, pageToken: token },
          });
          n += res.buckets.length;
          token = res.page?.nextPageToken ?? "";
          pages += 1;
        } while (token && pages < MAX_LIST_PAGES);
        if (cancelled) return;
        setBucketCount({ kind: "count", n });
      } catch {
        // A failed count is unknown, not zero.
        if (!cancelled) setBucketCount(COUNT_FAILED);
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [tenant.tenantId]);

  useEffect(() => {
    let cancelled = false;
    (async () => {
      try {
        const all = await listAllCollections({
          parent: `tenants/${tenant.tenantId}`,
        });
        if (cancelled) return;
        setOkCount({ kind: "count", n: all.length });
      } catch {
        if (!cancelled) setOkCount(COUNT_FAILED);
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [tenant.tenantId]);

  // A tenant with no budget is answered NotFound; any other failure leaves
  // the budget unknown, not unset.
  const budget = useQuery({
    queryKey: ["tenantBudget", tenant.tenantId, "overview"],
    // Read on every visit: the budget's own page may just have changed it.
    staleTime: 0,
    retry: false,
    queryFn: async ({ signal }) => {
      try {
        const res = await tenantBudgetClient.getTenantBudget(
          { tenantId: tenant.tenantId },
          notFoundIsAnswer({ signal }),
        );
        return res.budget ?? null;
      } catch (err) {
        if (err instanceof ConnectError && err.code === Code.NotFound) {
          return null;
        }
        throw err;
      }
    },
  });

  const changes = useQuery({
    queryKey: ["tenantRecentChanges", tenant.tenantId],
    staleTime: 0,
    retry: false,
    queryFn: ({ signal }) => readRecentChanges(tenant.tenantId, signal),
  });

  // The tenant as the layout read it, for the bucket a migration starts from.
  const detail = useQuery(tenantDetailQuery(tenant.slug));

  return (
    <div className="space-y-4">
      {/* Storage-first context: when the operator landed here from
          `/storage-backends/.../buckets/.../`, show a back-link so
          they can hop back into the bucket browser without losing
          their place in the IA. ?from=storage carries backend+bucket
          so the link is reversible. */}
      <StorageBreadcrumb />

      {/* ─── Status ────────────────────────────────────────────── */}
      <TenantStatusPanel
        trashed={tenant.trashed}
        tenantId={tenant.tenantId}
        slug={tenant.slug}
        budget={budget}
        changes={changes}
      />

      {/* ─── Identity and counts ───────────────────────────────── */}
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4">
        <div className="sm:col-span-2">
          <IdentityCard tenant={tenant} />
        </div>
        <CountTile
          href={`/tenants/${tenant.slug}/buckets`}
          label="Buckets"
          value={bucketCount}
          icon={ArchiveBoxIcon}
          accent="text-chart-2/85"
          subtitle="owned or granted"
        />
        <CountTile
          href={`/tenants/${tenant.slug}/collections`}
          label="Collections"
          value={okCount}
          icon={FolderIcon}
          accent="text-chart-4/85"
          subtitle="provisioned namespaces"
        />
      </div>

      {/* ─── Storage migration (ADR-0015 Phase 3) ──────────────── */}
      <StorageMigrationCard
        tenantId={tenant.tenantId}
        storageLayout={tenant.storageLayout || "shared"}
        sourceBucket={detail.data?.defaultBucket}
      />

      {/* ─── Recent activity ───────────────────────────────────── */}
      <Card>
        <CardHeader className="flex flex-row items-center justify-between">
          <CardTitle
            className="text-base"
            icon={ClipboardDocumentListIcon}
            tone={IconTone.Info}
          >
            Recent activity
          </CardTitle>
          <Link
            href={`/tenants/${tenant.slug}/audit-log`}
            className={cn(
              LINK_TARGET,
              "text-xs font-medium text-primary hover:underline",
            )}
          >
            View full audit →
          </Link>
        </CardHeader>
        <CardContent className="px-4 pb-4">
          {changes.isPending ? (
            <div className="space-y-2">
              {[0, 1, 2].map((i) => (
                <Skeleton key={i} className="h-9 w-full" />
              ))}
            </div>
          ) : changes.isError ? (
            <ListLoadError
              variant="inline"
              what="Recent activity"
              reason={errorMessage(changes.error)}
              error={changes.error}
              onRetry={() => void changes.refetch()}
            />
          ) : changes.data.entries.length === 0 ? (
            <p className={T.helper}>
              {changes.data.more
                ? NO_LATE_CHANGE
                : "Nothing has been changed in this tenant yet."}
            </p>
          ) : (
            <ul className="divide-y divide-border/60 -mx-2">
              {changes.data.entries.map((e) => (
                <AuditRow key={e.entryId} entry={e} />
              ))}
            </ul>
          )}
        </CardContent>
      </Card>
    </div>
  );
}

// ─── status panel ───────────────────────────────────────────────

/**
 * Where the tenant stands, at the top of its overview. The last change is the
 * newest of the page's own feed. The quota and the policy are read with the
 * same queries as their own tabs, so a change there moves the panel too.
 */
function TenantStatusPanel({
  trashed,
  tenantId,
  slug,
  budget,
  changes,
}: {
  trashed: boolean;
  tenantId: string;
  slug: string;
  budget: UseQueryResult<TenantBudget | null>;
  changes: UseQueryResult<RecentChanges>;
}) {
  const quota = useQuery(tenantQuotaQuery(tenantId));
  const policy = useQuery(effectivePolicyQuery(`tenants/${tenantId}`));
  const base = `/tenants/${slug}`;

  const health = tenantHealth(trashed);
  const cards: StatusCardSpec[] = [
    {
      title: "Health",
      ...health,
      help: "tenantTrash",
      ...(trashed
        ? { href: "/trash", linkLabel: "Restore it from the Trash" }
        : {}),
    },
    {
      title: "Quota",
      ...(quota.isError
        ? unread("The quota could not be read.")
        : quotaStanding(quota.data?.quota ?? null)),
      pending: quota.isPending,
      help: "quota",
      href: `${base}/quotas`,
      linkLabel: "Open quotas",
    },
    {
      title: "Budget",
      ...(budget.isError
        ? unread("The budget could not be read.")
        : budgetStanding(budget.data ?? null)),
      pending: budget.isPending,
      href: `${base}/budget`,
      linkLabel: "Open budget",
    },
    {
      title: "Last change",
      ...(changes.isError
        ? unread("The audit trail could not be read.")
        : lastChangeFact(changes.data)),
      pending: changes.isPending,
      href: `${base}/history`,
      linkLabel: "Open history",
    },
    {
      title: "Policy",
      ...(policy.isError
        ? unread("The effective policy could not be read.")
        : policyStanding(policy.data?.layers ?? [])),
      pending: policy.isPending,
      help: "policyLayers",
      href: `${base}/policies`,
      linkLabel: "Open policies",
    },
  ];
  return <StatusPanel label="Tenant status" cards={cards} />;
}

/** Said when the entries read hold only users' own saved settings. */
const NO_LATE_CHANGE =
  "Nothing but users' own console settings has been saved lately.";

/** A fact whose read failed: nobody has said, which is not a zero. */
function unread(detail: string) {
  return { tone: StatusTone.Unknown, value: "Unknown", detail };
}

/** The newest entry of the tenant's trail: what it was, by whom, and when. */
function lastChangeFact(
  changes: RecentChanges | undefined,
): Pick<StatusCardSpec, "tone" | "value" | "detail"> {
  const last = changes?.entries[0];
  if (!last) {
    return {
      tone: StatusTone.Unknown,
      value: "None yet",
      detail: changes?.more
        ? NO_LATE_CHANGE
        : "Nothing has been changed in this tenant.",
    };
  }
  const failed = last.errorMessage !== "";
  return {
    tone: failed ? StatusTone.Danger : StatusTone.Success,
    value: failed ? "Failed" : "Succeeded",
    detail: (
      <>
        {plainAction(last.action)}
        {last.actorSubject && (
          <>
            {" by "}
            <ActorName
              subject={last.actorSubject}
              tenantId={last.actorTenantId}
            />
          </>
        )}
        {", "}
        <RelativeTime ts={last.at} />
      </>
    ),
  };
}

// ─── tiles ──────────────────────────────────────────────────────

/** A tile's number: still counting, counted, or not countable. */
export type TileCount =
  { kind: "counting" } | { kind: "count"; n: number } | { kind: "failed" };
const COUNTING: TileCount = { kind: "counting" };
const COUNT_FAILED: TileCount = { kind: "failed" };
/** What a tile shows when its list could not be read: not a zero. */
const UNKNOWN_COUNT = "—";
const COUNT_FAILED_HINT = "Could not be counted: the list failed to load.";

function CountTile({
  href,
  label,
  value,
  icon: Icon,
  accent,
  subtitle,
}: {
  href: string;
  label: string;
  value: TileCount;
  icon: React.ElementType;
  accent: string;
  subtitle: string;
}) {
  return (
    <Link href={href} className={cn("group rounded-xl", FOCUS_RING)}>
      <Card className="h-full transition-colors hover:border-primary/40 hover:bg-card/60">
        <CardContent className="flex items-center gap-3 p-4">
          <div className="flex size-10 shrink-0 items-center justify-center rounded-md bg-secondary">
            <Icon className={cn("size-5", accent)} />
          </div>
          <div className="min-w-0 flex-1">
            <div className="text-2xl font-semibold tabular-nums leading-none">
              {value.kind === "counting" ? (
                <Skeleton className="h-7 w-12" />
              ) : value.kind === "failed" ? (
                <span
                  className="text-muted-foreground"
                  title={COUNT_FAILED_HINT}
                >
                  {UNKNOWN_COUNT}
                </span>
              ) : (
                formatCount(value.n)
              )}
            </div>
            <div className="mt-1 flex flex-wrap items-baseline gap-x-2 gap-y-1">
              <span className="text-sm font-medium">{label}</span>
              <span className={cn(T.hint, "leading-none")}>{subtitle}</span>
            </div>
          </div>
          <ArrowRightIcon className="size-4 shrink-0 text-muted-foreground transition-transform group-hover:translate-x-0.5 group-hover:text-foreground" />
        </CardContent>
      </Card>
    </Link>
  );
}

// ─── audit row ──────────────────────────────────────────────────

function AuditRow({ entry }: { entry: AuditLogEntry }) {
  const failed = !!entry.errorMessage;

  return (
    <li className="flex items-start gap-3 px-2 py-2 text-sm">
      <span
        className={cn(
          "mt-1.5 size-1.5 shrink-0 rounded-full",
          failed ? "bg-destructive" : "bg-success",
        )}
        aria-hidden
      />
      <div className="min-w-0 flex-1 space-y-0.5">
        <div className="flex items-baseline gap-2">
          <Link
            href={auditEntryHref(entry.entryId)}
            title={entry.action}
            className={cn(
              LINK_TARGET,
              "min-w-0 font-medium hover:text-primary hover:underline",
            )}
          >
            <span className="truncate">{plainAction(entry.action)}</span>
          </Link>
          {failed && <Badge variant="destructive">failed</Badge>}
        </div>
        <div
          className={cn(
            T.hint,
            "flex min-w-0 flex-wrap items-baseline gap-x-2",
          )}
        >
          <span className="text-muted-foreground">by</span>
          <span className="min-w-0 truncate text-xs">
            <ActorName
              subject={entry.actorSubject}
              tenantId={entry.actorTenantId}
            />
          </span>
          {entry.resourceName && (
            <>
              <span className="text-muted-foreground">on</span>
              <span
                className="min-w-0 truncate font-mono text-xs"
                title={entry.resourceName}
              >
                {resourceInTenant(entry.resourceName)}
              </span>
            </>
          )}
        </div>
      </div>
      <RelativeTime
        ts={entry.at}
        className={cn(T.hint, "shrink-0 whitespace-nowrap")}
      />
    </li>
  );
}
