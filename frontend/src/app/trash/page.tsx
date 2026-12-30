"use client";

// /trash — recovery view for soft-deleted tenants, marked by the
// `deleted_at` column (`001_initial_schema.sql`); TenantService gained RestoreTenant and
// PurgeTenant RPCs to drive recovery + hard-delete from the trash.
// This page uses ListTenants(only_trashed=true) for the source list
// and the two new RPCs for the row actions.
//
// Restore semantics:
//   - clears deleted_at, tenant returns to the active set
//   - slug/display_name are unique among live tenants; while slugs are
//     reserved no new tenant can take a trashed one's slug, and with
//     reservation off a restore whose slug was taken meanwhile is refused
//     with ALREADY_EXISTS
//
// Below the trashed tenants, the slugs purged tenants held (RetiredSlugs),
// each kept from a new tenant until it is released there.
//
// Purge semantics:
//   - hard-deletes the trashed row (FAILED_PRECONDITION if active)
//   - irreversible — confirmed first, as restore is
//
// Retention: the server reports purge_eligible_at = deleted_at +
// admin.tenants.trash_retention (default 30 days). Each row shows when the
// tenant was trashed and until when it is kept, and is marked
// "Past retention" once the window lapses. Marked, never purged — there is no
// unattended purge.

import { useMemo, useState } from "react";
import Link from "next/link";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import {
  ArchiveBoxIcon,
  ArrowUturnLeftIcon,
  TrashIcon,
} from "@heroicons/react/24/outline";

import { RetiredSlugs } from "@/components/features/tenants/RetiredSlugs";
import {
  TrashRetention,
  retentionDays,
  trashAge,
  trashedAgo,
} from "@/components/features/tenants/TrashAge";
import { PageHeader } from "@/components/layout/PageHeader";
import {
  ListBody,
  ListPage,
  PAGE_STACK,
} from "@/components/layout/templates/ListPage";
import { Button } from "@/components/ui/button";
import { HelpTip } from "@/components/ui/HelpTip";
import { IdentifierCopy } from "@/components/ui/IdentifierCopy";
import { RefreshButton } from "@/components/ui/RefreshButton";
import { SortableHead } from "@/components/ui/SortHeader";
import {
  Table,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { TablePagination } from "@/components/ui/TablePagination";
import { TableScope } from "@/components/ui/TableScope";
import { TableToolbar } from "@/components/ui/TableToolbar";
import type { Tenant } from "@/gen/paladin/admin/v1/types_pb";
import { useTableFacets } from "@/hooks/useTableFacets";
import { useTablePage } from "@/hooks/useTablePage";
import { useTableView } from "@/hooks/useTableView";
import { useTenants } from "@/hooks/useTenants";
import { emptyReason } from "@/lib/emptyState";
import { formatDate, formatDateTime } from "@/lib/format/locale";
import { formatTimestampUTC } from "@/lib/format/timestamp";
import { SECTION } from "@/lib/navigation/sections";
import { TABLE_IDS } from "@/lib/preferences/tableIds";
import { exportColumns, type TableColumns } from "@/lib/table/columns";
import { csvExport } from "@/lib/table/csv";
import type { Facet } from "@/lib/table/facets";
import { PAGE_TABLE } from "@/lib/table/urlState";
import type { SortAccessors } from "@/lib/table/view";
import { TEXT_LINK } from "@/lib/ui/links";
import { StatusTone } from "@/lib/ui/status";
import { T } from "@/lib/ui/typography";
import { cn } from "@/lib/utils";

import { PurgeTenantDialog } from "./PurgeTenantDialog";
import { RestoreTenantDialog } from "./RestoreTenantDialog";

/** This list's id in the user's table preferences. */
const TABLE_ID = TABLE_IDS.trash;

// Oldest first: the tenant nearest its retention deadline leads.
function byDeletedAt(a: Tenant, b: Tenant): number {
  return (
    Number(a.deletedAt?.seconds ?? 0n) - Number(b.deletedAt?.seconds ?? 0n)
  );
}

const COLUMN_COUNT = 4;

// A trashed tenant and where it stands in the retention window, read against
// the moment the list was fetched.
interface TrashRow {
  tenant: Tenant;
  pastRetention: boolean;
}

// Which trashed tenants show, by where they stand in the retention window.
const RETENTION_PAST = "past";
const RETENTION_WITHIN = "within";
const TRASH_FACETS: readonly Facet<TrashRow>[] = [
  {
    id: "retention",
    label: "Retention",
    values: (r) => [r.pastRetention ? RETENTION_PAST : RETENTION_WITHIN],
    options: [
      {
        value: RETENTION_PAST,
        label: "Past retention",
        tone: StatusTone.Warning,
      },
      { value: RETENTION_WITHIN, label: "Within retention" },
    ],
  },
];

type TrashColumn = "tenant" | "deleted" | "retention";
const tsDate = (t: Tenant["deletedAt"]) => (t ? timestampDate(t) : undefined);
const TRASH_SORT: SortAccessors<Tenant, TrashColumn> = {
  tenant: (t) => t.displayName || t.slug,
  deleted: (t) => tsDate(t.deletedAt),
  retention: (t) => tsDate(t.purgeEligibleAt),
};
const TRASH_SEARCH = (t: Tenant) => [t.displayName, t.slug, t.tenantId];

/**
 * The table's columns, which its header and an export both read. Retention
 * is written as the moment the tenant may be purged.
 */
const COLUMNS: TableColumns<Tenant, TrashColumn | "actions"> = {
  tenant: {
    header: "Tenant",
    text: (t) => (t.displayName ? `${t.displayName} (${t.slug})` : t.slug),
  },
  deleted: { header: "Deleted", text: (t) => formatTimestampUTC(t.deletedAt) },
  retention: {
    header: "Retention",
    text: (t) => formatTimestampUTC(t.purgeEligibleAt),
  },
  actions: { header: "Actions" },
};

/** What the page is for, with how long the server keeps a deleted tenant. */
function description(windowDays: number | null): string {
  const nothing =
    windowDays === null
      ? "Nothing is purged automatically."
      : `Their retention is ${windowDays} ${windowDays === 1 ? "day" : "days"}; nothing is purged automatically when it ends.`;
  return `Deleted tenants wait here until they are restored or purged. ${nothing}`;
}

export default function TrashPage() {
  // The trash, as its own cached list. Restore and purge take the row out at
  // once and put it back when refused (useTenants); they throw, and the
  // dialog that asked shows the refusal.
  const {
    tenants: trashedTenants,
    loading,
    error,
    failure,
    refetch,
    fetchedAt,
    restoreTenant,
    purgeTenant,
  } = useTenants("trashed");
  // The action awaiting the operator's confirmation. Both restore and purge
  // are asked first: either one changes which tenants exist.
  const [pending, setPending] = useState<{
    kind: "restore" | "purge";
    tenant: Tenant;
  } | null>(null);
  const close = () => setPending(null);

  const trashed = useMemo(
    () => [...trashedTenants].sort(byDeletedAt),
    [trashedTenants],
  );
  // Ages are read against the moment the list was fetched, so a row does not
  // change under the operator between refreshes.
  const now = useMemo(() => new Date(fetchedAt), [fetchedAt]);
  const rows = useMemo<TrashRow[]>(
    () =>
      trashed.map((tenant) => ({
        tenant,
        pastRetention: !!trashAge(tenant.deletedAt, tenant.purgeEligibleAt, now)
          ?.pastRetention,
      })),
    [trashed, now],
  );
  const windowDays = useMemo(() => {
    const first = trashed[0];
    const info = first && trashAge(first.deletedAt, first.purgeEligibleAt, now);
    return info ? retentionDays(info) : null;
  }, [trashed, now]);
  const facets = useTableFacets(rows, TRASH_FACETS, PAGE_TABLE, TABLE_ID);
  const inWindow = useMemo(
    () => facets.rows.map((r) => r.tenant),
    [facets.rows],
  );
  const view = useTableView(inWindow, {
    text: TRASH_SEARCH,
    accessors: TRASH_SORT,
    url: PAGE_TABLE,
    tableId: TABLE_ID,
  });
  const paged = useTablePage(view.rows, {
    url: PAGE_TABLE,
    tableId: TABLE_ID,
    resetOn: [view.query, facets.selection],
  });
  const sortProps = { current: view.sort, onSort: view.toggleSort };

  return (
    <div className={PAGE_STACK}>
      <TableScope id={TABLE_ID} sort={view.sort}>
        <ListPage
          header={
            <div className="space-y-1">
              <PageHeader
                title="Trash"
                titleAside={<HelpTip topic="tenantTrash" />}
                description={description(windowDays)}
                showDefaultActions={false}
              />
              <p className={T.helper}>
                Deleted objects are in their collection&apos;s trash:{" "}
                <Link href={SECTION.collections} className={TEXT_LINK}>
                  open Collections
                </Link>
                .
              </p>
            </div>
          }
          toolbar={
            <TableToolbar
              query={view.query}
              onQueryChange={view.setQuery}
              searchLabel="Search the trash"
              placeholder="Search by name, slug or id…"
              facets={facets.controls}
              savedFacets={facets.saved}
              csv={csvExport(TABLE_ID, exportColumns(COLUMNS), view.rows)}
              count={
                trashed.length > 0
                  ? { shown: view.rows.length, total: trashed.length }
                  : undefined
              }
              actions={<RefreshButton onClick={refetch} busy={loading} />}
            />
          }
          footer={<TablePagination {...paged.pagination} />}
        >
          <Table>
            <TableHeader>
              <TableRow>
                <SortableHead
                  label={COLUMNS.tenant.header}
                  column="tenant"
                  {...sortProps}
                />
                <SortableHead
                  label={COLUMNS.deleted.header}
                  column="deleted"
                  className="@md:w-40"
                  {...sortProps}
                />
                <SortableHead
                  label={COLUMNS.retention.header}
                  column="retention"
                  className="@md:w-56"
                  {...sortProps}
                />
                <TableHead className="@md:w-52">
                  <span className="sr-only">{COLUMNS.actions.header}</span>
                </TableHead>
              </TableRow>
            </TableHeader>
            <ListBody
              colSpan={COLUMN_COUNT}
              loading={loading && trashed.length === 0}
              error={
                error
                  ? {
                      what: "Deleted tenants",
                      reason: error,
                      error: failure,
                      onRetry: refetch,
                    }
                  : null
              }
              empty={
                view.rows.length === 0
                  ? {
                      icon: ArchiveBoxIcon,
                      what: "deleted tenants",
                      reason: emptyReason({ filtered: trashed.length > 0 }),
                      purpose:
                        "A deleted tenant lands here. Restore makes it active again; purge removes it for good.",
                      onClearFilters: () => {
                        view.setQuery("");
                        facets.clear();
                      },
                    }
                  : null
              }
            >
              {paged.rows.map((t) => {
                const info = trashAge(t.deletedAt, t.purgeEligibleAt, now);
                return (
                  <TableRow key={t.tenantId}>
                    <TableCell className="whitespace-normal">
                      <p className="font-medium">{t.displayName || t.slug}</p>
                      {t.displayName && (
                        <div className="mt-0.5 flex items-center gap-1">
                          <span
                            className={cn(T.codeSmall, "text-muted-foreground")}
                          >
                            {t.slug}
                          </span>
                          <IdentifierCopy
                            iconOnly
                            value={t.slug}
                            label={`slug ${t.slug}`}
                            className="p-1 [&_svg]:size-3"
                          />
                        </div>
                      )}
                    </TableCell>
                    <TableCell>
                      {info ? (
                        <div title={formatDateTime(info.deleted)}>
                          <p className="text-sm tabular-nums">
                            {formatDate(info.deleted)}
                          </p>
                          <p className={T.hint}>{trashedAgo(info.days)}</p>
                        </div>
                      ) : (
                        <span className={T.hint}>—</span>
                      )}
                    </TableCell>
                    <TableCell>
                      <TrashRetention
                        deletedAt={t.deletedAt}
                        purgeEligibleAt={t.purgeEligibleAt}
                        now={now}
                      />
                    </TableCell>
                    <TableCell>
                      <div className="flex justify-end gap-1.5">
                        <Button
                          size="sm"
                          variant="outline"
                          onClick={() =>
                            setPending({ kind: "restore", tenant: t })
                          }
                        >
                          <ArrowUturnLeftIcon className="size-3.5" />
                          Restore
                        </Button>
                        <Button
                          size="sm"
                          variant="ghost"
                          className="text-destructive hover:bg-destructive/10"
                          onClick={() =>
                            setPending({ kind: "purge", tenant: t })
                          }
                          aria-label={`Purge ${t.slug}`}
                        >
                          <TrashIcon className="size-3.5" />
                          Purge
                        </Button>
                      </div>
                    </TableCell>
                  </TableRow>
                );
              })}
            </ListBody>
          </Table>
        </ListPage>
      </TableScope>

      {pending?.kind === "restore" && (
        <RestoreTenantDialog
          tenant={pending.tenant}
          onClose={close}
          restoreTenant={restoreTenant}
        />
      )}
      {pending?.kind === "purge" && (
        <PurgeTenantDialog
          tenant={pending.tenant}
          now={now}
          onClose={close}
          purgeTenant={purgeTenant}
          restoreTenant={restoreTenant}
        />
      )}

      <RetiredSlugs />
    </div>
  );
}
