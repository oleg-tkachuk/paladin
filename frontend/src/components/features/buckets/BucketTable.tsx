"use client";

import { bucketDetailQuery } from "@/lib/queries/details";
import { IntentTableRow } from "@/components/ui/IntentTableRow";
import Link from "next/link";
import { ArchiveBoxIcon } from "@heroicons/react/24/outline";

import { Badge } from "@/components/ui/badge";
import { Card } from "@/components/ui/Card";
import { NoticeIcon } from "@/components/ui/Notice";
import { HelpTip } from "@/components/ui/HelpTip";
import { ListLoadError } from "@/components/ui/ListLoadError";
import { Skeleton } from "@/components/ui/Skeleton";
import { SortableHead } from "@/components/ui/SortHeader";
import {
  SHOWN_IN_CARD,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import type { Bucket } from "@/gen/paladin/admin/v1/types_pb";
import type { SortState } from "@/hooks/useTableSort";
import { backendHref, bucketHref, tenantHref } from "@/lib/navigation/hrefs";
import type { Facet } from "@/lib/table/facets";
import {
  PROVISION_STATE,
  PROVISION_STATES,
  provisionStatus,
} from "@/lib/bucketProvision";
import { noticeFromLabels } from "@/lib/notice";
import { LINK_TARGET } from "@/lib/ui/links";
import { T } from "@/lib/ui/typography";
import { cn } from "@/lib/utils";

import { BucketTenancyBadge } from "./BucketTenancyBadge";
import { ProvisionStateBadge } from "./ProvisionStateBadge";
import { PUBLIC_READ_LABEL, PublicReadBadge } from "./PublicReadBadge";
import type { TableColumns } from "@/lib/table/columns";
import { TenantHoverCard } from "@/components/features/hover/ResourceHoverCards";

/** A list of buckets as its export is named, after the resource it is in. */
export const BUCKETS_LIST = "buckets";

/** The columns a bucket list sorts by. */
export const BUCKET_SORT_COLUMNS = ["backend", "name"] as const;
/** The ones the platform's list sorts by, where owners differ. */
export const PLATFORM_BUCKET_SORT_COLUMNS = [
  ...BUCKET_SORT_COLUMNS,
  "owner",
] as const;
export type BucketSortColumn = (typeof PLATFORM_BUCKET_SORT_COLUMNS)[number];

/** How many grantees a row names before it counts the rest. */
export const GRANTEES_NAMED = 2;
/** What the shared-with column says for a bucket nobody was granted. */
export const NOT_SHARED_LABEL = "owner only";
/** How many skeleton rows stand in while the first page loads. */
const SKELETON_ROWS = 3;
/**
 * A cell of tenant names: one line, cut with an ellipsis, the full text on
 * hover. A tenant's display name is free text, and a long one widened the
 * table until its state and actions left the screen.
 */
const NAME_CELL_CLASS = "block max-w-40 truncate";
/**
 * The columns a narrow table gives up first, by its own width: who a bucket
 * is shared with, then its backend. Both come back in a phone's card.
 */
const BACKEND_CELL_CLASS = "hidden @3xl:table-cell";
const SHARED_CELL_CLASS = "hidden @4xl:table-cell";
/** The columns every row has: bucket, owner, shared with, state. */
const FIXED_COLUMNS = 4;

/** A tenant as a bucket row names it. */
export interface TenantLabel {
  slug: string;
  displayName: string;
}

export interface BucketTableProps {
  buckets: readonly Bucket[];
  /** The tenants the rows name, by tenant id; an unknown one shows its id. */
  tenants: ReadonlyMap<string, TenantLabel>;
  loading: boolean;
  error: string | null;
  /** The failure itself, which says what to do next. */
  failure?: unknown;
  onRetry: () => void;
  /** What the table says when there are no rows. */
  empty: React.ReactNode;
  /** The tenant whose list this is: its rows say owned or granted. */
  perspective?: string;
  sort?: SortState<BucketSortColumn>;
  onSort?: (column: BucketSortColumn) => void;
  /** The owner heading sorts too, on a list that knows how. */
  sortsByOwner?: boolean;
  /** The trailing cell of a row: its actions. */
  rowActions?: (bucket: Bucket) => React.ReactNode;
}

/** The tenants a list knows, keyed for the rows. */
export function tenantLabelMap(
  tenants: readonly ({ tenantId: string } & TenantLabel)[],
): ReadonlyMap<string, TenantLabel> {
  return new Map(
    tenants.map((t) => [
      t.tenantId,
      { slug: t.slug, displayName: t.displayName },
    ]),
  );
}

/**
 * The facets a list of buckets filters by: the backend it lives on (the ones
 * the loaded buckets name), whether it is shared (ADR-0032 made who it is
 * shared with the fact its settings reach), and where its provisioning
 * stands, named and toned as lib/bucketProvision has it.
 */
export const BUCKET_FACETS: readonly Facet<Bucket>[] = [
  { id: "backend", label: "Backend", values: (b) => [b.backendId] },
  {
    id: "sharing",
    label: "Sharing",
    values: (b) => [b.grantedTenantIds.length > 0 ? "shared" : "owner-only"],
    options: [
      { value: "shared", label: "Shared" },
      { value: "owner-only", label: "Owner only" },
    ],
  },
  {
    id: "state",
    label: "State",
    values: (b) => [b.provisionState || PROVISION_STATE.ready],
    options: PROVISION_STATES.map((state) => ({
      value: state,
      ...provisionStatus(state),
    })),
  },
];

/** The facets of a list across owners: whose a bucket is, then the rest. */
export function platformBucketFacets(
  tenants: ReadonlyMap<string, TenantLabel>,
): readonly Facet<Bucket>[] {
  return [
    {
      id: "owner",
      label: "Owner",
      values: (b) => [b.ownerTenantId],
      optionLabel: (id) => tenantLabel(tenants, id),
    },
    ...BUCKET_FACETS,
  ];
}

/** The name a row gives a tenant: its display name, its slug, its id. */
export function tenantLabel(
  tenants: ReadonlyMap<string, TenantLabel>,
  id: string,
): string {
  const t = tenants.get(id);
  return t?.displayName || t?.slug || id;
}

/** A bucket's state as its badges say it: "Ready", "Ready public". */
function bucketStateText(b: Bucket): string {
  const state = provisionStatus(b.provisionState).label;
  return b.publicRead ? `${state} ${PUBLIC_READ_LABEL}` : state;
}

/**
 * A bucket list's columns, which its header and an export both read. The
 * table leaves out the backend when every row shares one; an export keeps it.
 */
export function bucketColumns(
  tenants: ReadonlyMap<string, TenantLabel>,
): TableColumns<Bucket, BucketSortColumn | "shared" | "state" | "actions"> {
  return {
    name: { header: "Bucket", text: (b) => b.bucketId },
    backend: { header: "Backend", text: (b) => b.backendId },
    owner: {
      header: "Owner",
      text: (b) => tenantLabel(tenants, b.ownerTenantId),
    },
    shared: {
      header: "Shared with",
      text: (b) =>
        b.grantedTenantIds.length === 0
          ? NOT_SHARED_LABEL
          : b.grantedTenantIds.map((id) => tenantLabel(tenants, id)).join(", "),
    },
    state: { header: "State", text: bucketStateText },
    actions: { header: "Actions" },
  };
}

/** Whether the rows span more than one backend. */
export function spansBackends(buckets: readonly Bucket[]): boolean {
  return new Set(buckets.map((b) => b.backendId)).size > 1;
}

/**
 * One list of buckets for every page that shows them (ADR-0033): the
 * platform's, a backend's and a tenant's. Each row says who owns the bucket
 * and who it is shared with — the tenants its settings reach — and links to
 * the bucket's one page. The backend column appears only when the rows span
 * more than one backend.
 */
export function BucketTable({
  buckets,
  tenants,
  loading,
  error,
  failure,
  onRetry,
  empty,
  perspective,
  sort,
  onSort,
  sortsByOwner = false,
  rowActions,
}: BucketTableProps) {
  const showBackend = spansBackends(buckets);
  const cols = bucketColumns(tenants);
  const columns = FIXED_COLUMNS + (showBackend ? 1 : 0) + (rowActions ? 1 : 0);

  const head = (label: string, column: BucketSortColumn, className = "") =>
    sort && onSort ? (
      <SortableHead
        className={className}
        label={label}
        column={column}
        current={sort}
        onSort={onSort}
      />
    ) : (
      <TableHead className={className}>{label}</TableHead>
    );

  return (
    <Card className="p-0">
      <Table>
        <TableHeader>
          <TableRow>
            {head(cols.name.header, "name")}
            {showBackend &&
              head(cols.backend.header, "backend", BACKEND_CELL_CLASS)}
            {sortsByOwner ? (
              head(cols.owner.header, "owner")
            ) : (
              <TableHead>{cols.owner.header}</TableHead>
            )}
            <TableHead className={SHARED_CELL_CLASS}>
              <span className="inline-flex items-center gap-2">
                {cols.shared.header}
                <HelpTip topic="bucketGrants" />
              </span>
            </TableHead>
            <TableHead className="@md:w-40">{cols.state.header}</TableHead>
            {rowActions && (
              <TableHead className="w-12 text-right">
                <span className="sr-only">{cols.actions.header}</span>
              </TableHead>
            )}
          </TableRow>
        </TableHeader>
        <TableBody>
          {loading && buckets.length === 0 ? (
            Array.from({ length: SKELETON_ROWS }, (_, i) => (
              <TableRow key={`s-${i}`}>
                <TableCell colSpan={columns} className="py-3">
                  <Skeleton className="h-7 w-full" />
                </TableCell>
              </TableRow>
            ))
          ) : error ? (
            // "No buckets" for a failed list invites creating one that exists.
            <TableRow>
              <TableCell colSpan={columns} className="h-48 text-center">
                <ListLoadError
                  what="Buckets"
                  reason={error}
                  error={failure}
                  onRetry={onRetry}
                />
              </TableCell>
            </TableRow>
          ) : buckets.length === 0 ? (
            <TableRow>
              <TableCell colSpan={columns} className="h-48 text-center">
                {empty}
              </TableCell>
            </TableRow>
          ) : (
            buckets.map((b) => (
              <BucketRow
                key={`${b.backendId}/${b.bucketId}`}
                bucket={b}
                tenants={tenants}
                perspective={perspective}
                showBackend={showBackend}
                actions={rowActions?.(b)}
              />
            ))
          )}
        </TableBody>
      </Table>
    </Card>
  );
}

function BucketRow({
  bucket: b,
  tenants,
  perspective,
  showBackend,
  actions,
}: {
  bucket: Bucket;
  tenants: ReadonlyMap<string, TenantLabel>;
  perspective?: string;
  showBackend: boolean;
  actions?: React.ReactNode;
}) {
  const grantees = b.grantedTenantIds;
  const named = grantees.slice(0, GRANTEES_NAMED);
  const more = grantees.length - named.length;
  const notice = noticeFromLabels(b.labels);
  return (
    <IntentTableRow
      className="group"
      query={bucketDetailQuery(b.backendId, b.bucketId)}
    >
      {/* The bucket takes what the other columns leave, and its name wraps
          there: an id cut short could be another bucket's. */}
      <TableCell className="w-full @md:max-w-0">
        <div className="flex items-center gap-2">
          <Link
            href={bucketHref(b.backendId, b.bucketId)}
            className="flex min-w-0 items-center gap-3 hover:text-primary"
          >
            <div className="flex size-8 shrink-0 items-center justify-center rounded-md bg-chart-2/15 text-chart-2 ring-1 ring-chart-2/30">
              <ArchiveBoxIcon className="size-4" />
            </div>
            <div className="min-w-0">
              <div className={cn(T.code, "break-all group-hover:underline")}>
                {b.bucketId}
              </div>
              {b.displayName && (
                <div className={cn(T.hint, "truncate")}>{b.displayName}</div>
              )}
            </div>
          </Link>
          {/* Beside the link, not in it: the glyph takes focus itself. */}
          {notice && <NoticeIcon notice={notice} />}
        </div>
      </TableCell>
      {showBackend && (
        <TableCell className={cn(BACKEND_CELL_CLASS, SHOWN_IN_CARD)}>
          <Link
            href={backendHref(b.backendId)}
            className={cn(LINK_TARGET, "hover:text-primary")}
          >
            <Badge variant="info" className={T.code}>
              {b.backendId}
            </Badge>
          </Link>
        </TableCell>
      )}
      <TableCell>
        <div className="flex flex-wrap items-center gap-2">
          {perspective && (
            <BucketTenancyBadge owned={b.ownerTenantId === perspective} />
          )}
          <TenantHoverCard handle={b.ownerTenantId}>
            <Link
              href={tenantHref(b.ownerTenantId)}
              title={b.ownerTenantId}
              className={cn(LINK_TARGET, "text-sm hover:text-primary")}
            >
              <span className={NAME_CELL_CLASS}>
                {tenantLabel(tenants, b.ownerTenantId)}
              </span>
            </Link>
          </TenantHoverCard>
        </div>
      </TableCell>
      <TableCell className={cn(SHARED_CELL_CLASS, SHOWN_IN_CARD, "text-sm")}>
        {grantees.length === 0 ? (
          <span className="text-muted-foreground">{NOT_SHARED_LABEL}</span>
        ) : (
          <span
            className={NAME_CELL_CLASS}
            title={grantees.map((id) => tenantLabel(tenants, id)).join(", ")}
          >
            {named.map((id) => tenantLabel(tenants, id)).join(", ")}
            {more > 0 && (
              <span className="text-muted-foreground"> +{more}</span>
            )}
          </span>
        )}
      </TableCell>
      <TableCell>
        <div className="flex flex-wrap items-center gap-1">
          <ProvisionStateBadge state={b.provisionState} />
          {b.publicRead && <PublicReadBadge />}
        </div>
      </TableCell>
      {actions !== undefined && (
        <TableCell className="text-right">{actions}</TableCell>
      )}
    </IntentTableRow>
  );
}
