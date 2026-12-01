"use client";

// /storage-backends — platform-admin index of registered S3-compatible
// backends. Buckets FK into this table; Tenants pick one of these
// (paired with a Bucket) at creation as their default binding. Without
// at least one backend row the rest of the platform can't provision
// anything, so this is the first thing an operator hits on a fresh
// install.
//
// One row per backend, one line per row: who it is, where it lives, the
// state it is in, what the last probe found. Every state change sits behind
// the row's menu or the bulk bar, and disabling asks first.

import { usePageAction } from "@/context/ActionsContext";
import { CREATE_ACTION } from "@/lib/paletteActions";
import { ListBody, ListPage } from "@/components/layout/templates/ListPage";
import { emptyReason } from "@/lib/emptyState";
import React, { Fragment, useEffect, useMemo, useState } from "react";
import Link from "next/link";
import {
  ArrowPathIcon,
  ArrowTopRightOnSquareIcon,
  CloudIcon,
  EllipsisHorizontalIcon,
  NoSymbolIcon,
  PauseCircleIcon,
  PlayCircleIcon,
  PlusIcon,
  ServerStackIcon,
  WrenchScrewdriverIcon,
} from "@heroicons/react/24/outline";

import { PageHeader } from "@/components/layout/PageHeader";
import { useBackends } from "@/hooks/useBackends";
import { BackendRegisterDialog } from "./BackendRegisterDialog";
import { STORAGE_KIND_LABELS } from "@/lib/storageKind";
import { useNotification } from "@/components/ui/Notification";
import { TableToolbar } from "@/components/ui/TableToolbar";
import { SortableHead } from "@/components/ui/SortHeader";
import { useTableSort } from "@/hooks/useTableSort";
import { useTableQuery } from "@/hooks/useTableUrl";
import { PAGE_TABLE } from "@/lib/table/urlState";
import { sortRows, type SortAccessors } from "@/lib/table/view";
import { ConfirmModal, type Affected } from "@/components/ui/ConfirmModal";
import { SelectionBar } from "@/components/ui/SelectionBar";
import { Separator } from "@/components/ui/separator";

import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Badge } from "@/components/ui/badge";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import {
  Table,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { cn } from "@/lib/utils";
import { searchFilter } from "@/lib/cel";
import {
  GUESSED_PROVIDER_HINT,
  GUESSED_PROVIDER_LABEL,
  providerLabel,
} from "@/lib/storageProvider";
import {
  COMPATIBLE_VARIANT,
  compatibilityBadge,
  featureWarnings,
} from "@/lib/storageFeatures";
import { errorMessage } from "@/hooks/errorContract";
import type { StorageBackend } from "@/gen/paladin/admin/v1/types_pb";
import { BACKEND_FACETS, healthView, lifecycleState } from "./backendView";
import { useTableFacets } from "@/hooks/useTableFacets";
import { useTablePage } from "@/hooks/useTablePage";
import { TablePagination } from "@/components/ui/TablePagination";
import { TableScope } from "@/components/ui/TableScope";
import { exportColumns, type TableColumns } from "@/lib/table/columns";
import { csvExport } from "@/lib/table/csv";
import { StatusDot } from "@/components/ui/StatusIcon";
import { STATUS_BADGE } from "@/lib/ui/status";
import { StatusBar, tallyStatus } from "@/components/ui/StatusBar";
import { ViewModeSwitcher } from "@/components/ui/ViewModeSwitcher";
import { useTableViewMode } from "@/hooks/useTableViewMode";
import { backendStatus } from "./backendView";
import { BackendSummary, BackendTiles } from "./BackendViews";
import { TABLE_IDS } from "@/lib/preferences/tableIds";

/** This list's id in the user's table preferences. */
const TABLE_ID = TABLE_IDS.storageBackends;

// Checkbox, backend, storage, region, state, health, menu.
const COLUMN_COUNT = 7;
// Trails the search box so a refetch does not fire per keystroke.
const SEARCH_DEBOUNCE_MS = 300;

type Action =
  "enable" | "disable" | "drain" | "undrain" | "maintenance" | "unmaintenance";

// What each action is called, and the toast that reports it.
const ACTION_TEXT: Record<
  Action,
  { bulkLabel: string; button: string; done: string; failed: string }
> = {
  enable: {
    bulkLabel: "Bulk enable",
    button: "Enable",
    done: "Backend enabled",
    failed: "Could not change backend state",
  },
  disable: {
    bulkLabel: "Bulk disable",
    button: "Disable",
    done: "Backend disabled",
    failed: "Could not change backend state",
  },
  drain: {
    bulkLabel: "Bulk drain",
    button: "Drain",
    done: "Backend draining (read-only)",
    failed: "Could not change drain state",
  },
  undrain: {
    bulkLabel: "Bulk undrain",
    button: "Undrain",
    done: "Backend writable",
    failed: "Could not change drain state",
  },
  maintenance: {
    bulkLabel: "Bulk maintenance",
    button: "Maintenance",
    done: "Backend flagged for maintenance",
    failed: "Could not change maintenance flag",
  },
  unmaintenance: {
    bulkLabel: "Bulk clear maintenance",
    button: "Clear maintenance",
    done: "Maintenance flag cleared",
    failed: "Could not change maintenance flag",
  },
};

// The bulk bar's pairs: each pair sets one flag on and off.
const BULK_GROUPS: readonly (readonly [Action, Action])[] = [
  ["enable", "disable"],
  ["drain", "undrain"],
  ["maintenance", "unmaintenance"],
];

// applies reports whether an action changes a given backend's state, so a
// no-op is skipped rather than firing a pointless RPC. Drain and undrain only
// apply to an ENABLED backend: a disabled one already rejects everything.
// Maintenance is advisory and orthogonal, settable in any state.
function applies(b: StorageBackend, action: Action): boolean {
  switch (action) {
    case "enable":
      return !b.enabled;
    case "disable":
      return b.enabled;
    case "drain":
      return b.enabled && !b.readOnly;
    case "undrain":
      return b.enabled && b.readOnly;
    case "maintenance":
      return !b.maintenance;
    case "unmaintenance":
      return b.maintenance;
  }
}

// The disable confirmation: what stops, so the click is not a surprise.
const DISABLE_CONSEQUENCE =
  "Buckets on it stop serving reads and writes until it is enabled again. " +
  "The configured default backend cannot be disabled.";

// The list is searched on the server and loaded whole, so it sorts here.
const SORT_COLUMNS = [
  "backend",
  "storage",
  "region",
  "state",
  "health",
] as const;
type BackendColumn = (typeof SORT_COLUMNS)[number];

/** The table's columns, which its header and an export both read. */
const COLUMNS: TableColumns<StorageBackend, BackendColumn | "actions"> = {
  backend: { header: "Backend", text: (b) => b.backendId },
  storage: {
    header: "Storage",
    text: (b) => STORAGE_KIND_LABELS[b.kind] ?? "",
  },
  region: { header: "Region", text: (b) => b.region },
  state: { header: "State", text: (b) => lifecycleState(b).label },
  health: { header: "Health", text: (b) => healthView(b).label },
  actions: { header: "Actions" },
};
const BACKEND_SORT: SortAccessors<StorageBackend, BackendColumn> = {
  backend: (b) => b.backendId,
  storage: (b) => STORAGE_KIND_LABELS[b.kind] || undefined,
  region: (b) => b.region || undefined,
  state: (b) => lifecycleState(b).label,
  health: (b) => healthView(b).label,
};

export default function StorageBackendsPage() {
  // The search is server-side, like /buckets: the derived `search` field
  // joins id, display name, region and endpoint. The facets narrow what it
  // returns here instead. A choice of several states is a disjunction, which
  // pushes nothing down (src/lib/cel.ts), and the counts beside each answer
  // need every state loaded anyway; a platform has backends by the handful.
  const [search, setSearch] = useTableQuery(PAGE_TABLE);
  const [debouncedSearch, setDebouncedSearch] = useState(search);
  const {
    backends,
    loading,
    refetch,
    createBackend,
    setBackendEnabled,
    setBackendReadOnly,
    setBackendMaintenance,
    error: listError,
  } = useBackends({ filter: searchFilter(debouncedSearch) });
  const { showNotification } = useNotification();
  const facets = useTableFacets(backends, BACKEND_FACETS, PAGE_TABLE, TABLE_ID);
  const { sort, toggleSort } = useTableSort<BackendColumn>(undefined, {
    url: PAGE_TABLE,
    tableId: TABLE_ID,
    columns: SORT_COLUMNS,
  });
  const sortProps = { current: sort, onSort: toggleSort };
  const { view, setView } = useTableViewMode(TABLE_ID);
  const sorted = useMemo(
    () => sortRows(facets.rows, sort, BACKEND_SORT),
    [facets.rows, sort],
  );
  const paged = useTablePage(sorted, {
    url: PAGE_TABLE,
    tableId: TABLE_ID,
    resetOn: [search, facets.selection],
  });

  // The backend a row action is running on; its menu stays disabled meanwhile.
  const [busyId, setBusyId] = useState<string | null>(null);
  // Multi-select for bulk actions (client-side fan-out over the per-backend
  // OCC-guarded RPCs — each backend carries its own resource_version).
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [bulkBusy, setBulkBusy] = useState(false);
  // Disabling asks first: one backend from a row menu, or the selection.
  const [confirmDisable, setConfirmDisable] = useState<
    StorageBackend | "selection" | null
  >(null);
  const [createOpen, setCreateOpen] = useState(false);
  // The palette offers the create while this page is on screen.
  usePageAction({
    id: CREATE_ACTION.storageBackend,
    label: "New backend",
    description: "An S3-compatible storage target",
    icon: PlusIcon,
    category: "create",
    perform: () => setCreateOpen(true),
  });

  useEffect(() => {
    const t = setTimeout(() => setDebouncedSearch(search), SEARCH_DEBOUNCE_MS);
    return () => clearTimeout(t);
  }, [search]);

  const call = (b: StorageBackend, action: Action) => {
    switch (action) {
      case "enable":
        return setBackendEnabled(b.backendId, true, b.resourceVersion);
      case "disable":
        return setBackendEnabled(b.backendId, false, b.resourceVersion);
      case "drain":
        return setBackendReadOnly(b.backendId, true, b.resourceVersion);
      case "undrain":
        return setBackendReadOnly(b.backendId, false, b.resourceVersion);
      case "maintenance":
        return setBackendMaintenance(b.backendId, true, b.resourceVersion);
      case "unmaintenance":
        return setBackendMaintenance(b.backendId, false, b.resourceVersion);
    }
  };

  // The server refuses to disable the configured default backend
  // (FailedPrecondition) and a stale resource_version (Aborted); both reach
  // the operator as a toast rather than a raw error.
  const runRow = async (b: StorageBackend, action: Action) => {
    setBusyId(b.backendId);
    try {
      await call(b, action);
      showNotification({
        type: "success",
        title: ACTION_TEXT[action].done,
        message: b.backendId,
      });
    } catch (err) {
      showNotification({
        type: "error",
        title: ACTION_TEXT[action].failed,
        message: errorMessage(err),
      });
    } finally {
      setBusyId(null);
    }
  };

  const clearSelection = () => setSelected(new Set());

  const toggleSelect = (id: string, on: boolean) =>
    setSelected((prev) => {
      const next = new Set(prev);
      if (on) next.add(id);
      else next.delete(id);
      return next;
    });

  const runBulk = async (action: Action) => {
    const targets = backends.filter((b) => selected.has(b.backendId));
    const applicable = targets.filter((b) => applies(b, action));
    if (applicable.length === 0) {
      showNotification({
        type: "success",
        title: "Nothing to do",
        message: "No selected backend is in a state this action changes.",
      });
      return;
    }
    setBulkBusy(true);
    // allSettled so one rejection (disabling the default backend, say) does
    // not abort the rest; failures are reported per backend.
    const results = await Promise.allSettled(
      applicable.map((b) => call(b, action)),
    );
    const failedIds = applicable
      .filter((_, i) => results[i].status === "rejected")
      .map((b) => b.backendId);
    const ok = results.length - failedIds.length;
    const skipped = targets.length - applicable.length;
    showNotification({
      type: failedIds.length > 0 ? "error" : "success",
      title:
        `${ACTION_TEXT[action].button}: ${ok} ok` +
        (failedIds.length ? `, ${failedIds.length} failed` : "") +
        (skipped ? `, ${skipped} skipped` : ""),
      message: failedIds.length ? failedIds.join(", ") : undefined,
    });
    setBulkBusy(false);
    clearSelection();
    void refetch();
  };

  const startBulk = (action: Action) => {
    if (action === "disable") setConfirmDisable("selection");
    else void runBulk(action);
  };

  // The backends a bulk disable reaches, by id: those of the selection that
  // are enabled now, which runBulk disables and the rest it skips. Listed,
  // not typed: enabling them again undoes it.
  const disableIds = backends
    .filter((b) => selected.has(b.backendId) && applies(b, "disable"))
    .map((b) => b.backendId);
  const disableAffected: Affected = {
    heading: `${disableIds.length} ${disableIds.length === 1 ? "backend" : "backends"} to disable`,
    items: disableIds,
  };

  const confirmDisableNow = async () => {
    const target = confirmDisable;
    setConfirmDisable(null);
    if (target === "selection") await runBulk("disable");
    else if (target) await runRow(target, "disable");
  };

  const hasFilters = search.trim() !== "" || facets.active > 0;
  // The empty state's way back when the search and the facets hid every row.
  const clearFilters = () => {
    setSearch("");
    facets.clear();
  };
  // The debounce has not fired yet, or its refetch is still running.
  const searchPending = search.trim() !== debouncedSearch.trim() || loading;
  // "All" is every row on screen: selecting all while the list is narrowed
  // to the disabled backends selects those on this page, not the ones the
  // facets hide or another page holds.
  const onScreen = paged.rows;
  const allSelected =
    onScreen.length > 0 && onScreen.every((b) => selected.has(b.backendId));

  // Tiles of the page the table would show, or a summary of every row it
  // pages through; the table itself while there are none, so loading, a
  // failure and an empty list read as it says them.
  const showRows = sorted.length > 0 && !listError;
  const otherView =
    showRows && view === "tiles" ? (
      <BackendTiles backends={paged.rows} />
    ) : showRows && view === "summary" ? (
      <BackendSummary backends={sorted} />
    ) : undefined;

  return (
    <TableScope id={TABLE_ID} sort={sort}>
      <ListPage
        // A summary counts every row, so it has no pages to step through.
        footer={
          view === "summary" ? undefined : (
            <TablePagination {...paged.pagination} />
          )
        }
        header={
          <>
            <PageHeader
              title="Storage Backends"
              description="Physical S3-compatible targets. Buckets and tenants bind here."
              showDefaultActions={false}
              actions={
                <>
                  <ViewModeSwitcher value={view} onChange={setView} />
                  <Button size="sm" onClick={() => setCreateOpen(true)}>
                    <PlusIcon className="size-4" />
                    New backend
                  </Button>
                </>
              }
            />
            <StatusBar segments={tallyStatus(sorted, backendStatus)} />
          </>
        }
        view={otherView}
        toolbar={
          <TableToolbar
            query={search}
            onQueryChange={setSearch}
            searchLabel="Search storage backends"
            placeholder="Search by ID, name, region, endpoint…"
            facets={facets.controls}
            savedFacets={facets.saved}
            csv={csvExport(TABLE_ID, exportColumns(COLUMNS), sorted)}
            count={{ shown: sorted.length, total: backends.length }}
            actions={
              <>
                <Button
                  variant="outline"
                  size="icon"
                  onClick={() => void refetch()}
                  aria-label="Refresh"
                >
                  <ArrowPathIcon
                    className={cn("size-4", loading && "animate-spin")}
                  />
                </Button>
              </>
            }
          />
        }
      >
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead className="w-10">
                <Checkbox
                  aria-label="Select all backends"
                  checked={allSelected}
                  onCheckedChange={(v) =>
                    setSelected(
                      v === true
                        ? new Set(onScreen.map((b) => b.backendId))
                        : new Set(),
                    )
                  }
                />
              </TableHead>
              <SortableHead
                label={COLUMNS.backend.header}
                column="backend"
                {...sortProps}
              />
              <SortableHead
                label={COLUMNS.storage.header}
                column="storage"
                className="hidden @2xl:table-cell"
                {...sortProps}
              />
              <SortableHead
                label={COLUMNS.region.header}
                column="region"
                className="hidden @4xl:table-cell"
                {...sortProps}
              />
              <SortableHead
                label={COLUMNS.state.header}
                column="state"
                {...sortProps}
              />
              <SortableHead
                label={COLUMNS.health.header}
                column="health"
                className="hidden @lg:table-cell"
                {...sortProps}
              />
              <TableHead className="w-12">
                <span className="sr-only">{COLUMNS.actions.header}</span>
              </TableHead>
            </TableRow>
          </TableHeader>
          <ListBody
            colSpan={COLUMN_COUNT}
            loading={loading && backends.length === 0}
            // A list that FAILED is not an empty one: "none registered yet"
            // would invite registering a second row for the same store.
            error={
              listError
                ? {
                    what: "Storage backends",
                    reason: listError,
                    onRetry: () => void refetch(),
                  }
                : null
            }
            empty={
              sorted.length === 0
                ? {
                    icon: CloudIcon,
                    what: "storage backends",
                    // Three states, not two: the debounce has not fired, the
                    // request is in flight, or the server found nothing.
                    // Collapsing the first two into "no match" tells an
                    // operator their backend is gone while they type.
                    reason: emptyReason({
                      pending: searchPending,
                      filtered: hasFilters,
                    }),
                    onClearFilters: clearFilters,
                    purpose:
                      "A storage backend is an S3-compatible store Paladin keeps objects in.",
                    action: {
                      label: "Register the first backend",
                      onClick: () => setCreateOpen(true),
                    },
                  }
                : null
            }
          >
            {onScreen.map((b) => (
              <BackendRow
                key={b.backendId}
                backend={b}
                selected={selected.has(b.backendId)}
                busy={busyId === b.backendId}
                onSelect={(on) => toggleSelect(b.backendId, on)}
                onAction={(action) =>
                  action === "disable"
                    ? setConfirmDisable(b)
                    : void runRow(b, action)
                }
              />
            ))}
          </ListBody>
        </Table>
      </ListPage>

      <SelectionBar count={selected.size} onClear={clearSelection}>
        {BULK_GROUPS.map((group, g) => (
          <Fragment key={group[0]}>
            {g > 0 && <Separator orientation="vertical" className="my-1" />}
            {group.map((action) => (
              <Button
                key={action}
                size="sm"
                variant="ghost"
                aria-label={ACTION_TEXT[action].bulkLabel}
                disabled={bulkBusy}
                onClick={() => startBulk(action)}
              >
                {ACTION_TEXT[action].button}
              </Button>
            ))}
          </Fragment>
        ))}
      </SelectionBar>

      <ConfirmModal
        isOpen={confirmDisable !== null}
        onClose={() => setConfirmDisable(null)}
        onConfirm={confirmDisableNow}
        type="warning"
        title={
          confirmDisable === "selection"
            ? `Disable ${selected.size} selected backends?`
            : `Disable ${confirmDisable?.backendId ?? ""}?`
        }
        message={DISABLE_CONSEQUENCE}
        confirmText="Disable"
        affected={confirmDisable === "selection" ? disableAffected : undefined}
      />

      <BackendRegisterDialog
        open={createOpen}
        onOpenChange={setCreateOpen}
        createBackend={createBackend}
      />
    </TableScope>
  );
}

function BackendRow({
  backend: b,
  selected,
  busy,
  onSelect,
  onAction,
}: {
  backend: StorageBackend;
  selected: boolean;
  busy: boolean;
  onSelect: (on: boolean) => void;
  onAction: (action: Action) => void;
}) {
  const detailHref = `/storage-backends/${encodeURIComponent(b.backendId)}`;
  const provider = providerLabel(b);
  const kind = STORAGE_KIND_LABELS[b.kind] || "—";
  const state = lifecycleState(b);
  const health = healthView(b);
  const compat = compatibilityBadge(b);
  const compatWhy = featureWarnings(b)
    .map((w) => w.text)
    .join("\n");

  return (
    <TableRow className="group" data-state={selected ? "selected" : undefined}>
      <TableCell className="w-10">
        <Checkbox
          aria-label={`Select ${b.backendId}`}
          checked={selected}
          onCheckedChange={(v) => onSelect(v === true)}
        />
      </TableCell>

      <TableCell>
        <Link href={detailHref} className="flex items-center gap-3 min-w-0">
          <div className="flex size-8 shrink-0 items-center justify-center rounded-md bg-chart-2/15 text-chart-2 ring-1 ring-chart-2/30">
            <ServerStackIcon className="size-4" />
          </div>
          <div className="min-w-0">
            <div className="font-medium break-all group-hover:underline">
              {b.backendId}
            </div>
            <div className="truncate text-xs text-muted-foreground">
              {b.displayName || <span className="italic">unnamed</span>}
            </div>
          </div>
        </Link>
      </TableCell>

      <TableCell className="hidden @2xl:table-cell">
        <div className="text-sm">
          {provider.label === "—" ? (
            <span className="text-muted-foreground">{kind}</span>
          ) : (
            <span>
              {provider.label}
              {/* A bare "?" used to say this, and said it to nobody. */}
              {provider.derived && (
                <span
                  className="text-muted-foreground"
                  title={GUESSED_PROVIDER_HINT}
                >
                  {" "}
                  {GUESSED_PROVIDER_LABEL}
                </span>
              )}
              <span className="text-muted-foreground"> · {kind}</span>
            </span>
          )}
        </div>
        <div
          className="max-w-72 truncate font-mono text-xs text-muted-foreground"
          title={b.endpoint}
        >
          {b.endpoint || "—"}
        </div>
      </TableCell>

      <TableCell className="hidden @4xl:table-cell font-mono text-xs text-muted-foreground">
        {b.region || "—"}
      </TableCell>

      <TableCell>
        <div className="flex flex-wrap items-center gap-1.5">
          <Badge variant={STATUS_BADGE[state.tone]}>{state.label}</Badge>
          {b.maintenance && (
            <Badge variant="suspended">
              <WrenchScrewdriverIcon />
              Maintenance
            </Badge>
          )}
        </div>
      </TableCell>

      {/* What the last probes found: connectivity (advisory, does not gate
          ops) and the S3 features Paladin uses (ADR-0026). The features
          badge appears only when they need a look: "Compatible" beside the
          kind's "S3-compatible" read as the same fact twice, and widened the
          table to say nothing. The detail page always shows it. */}
      <TableCell className="hidden @lg:table-cell">
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
          <span
            className="inline-flex items-center gap-1.5 text-sm"
            title={health.title}
          >
            <StatusDot tone={health.tone} />
            {health.label}
          </span>
          {compat.variant !== COMPATIBLE_VARIANT && (
            <Badge variant={compat.variant} title={compatWhy || undefined}>
              {compat.label}
            </Badge>
          )}
        </div>
      </TableCell>

      <TableCell className="text-right">
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button
              variant="ghost"
              size="icon"
              className="size-8"
              disabled={busy}
              aria-label={`Actions for ${b.backendId}`}
            >
              {busy ? (
                <ArrowPathIcon className="size-4 animate-spin" />
              ) : (
                <EllipsisHorizontalIcon className="size-4" />
              )}
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end">
            <DropdownMenuItem asChild>
              <Link href={detailHref}>
                <ArrowTopRightOnSquareIcon className="size-4" />
                Open details
              </Link>
            </DropdownMenuItem>
            <DropdownMenuSeparator />
            {b.enabled && (
              <DropdownMenuItem
                onSelect={() => onAction(b.readOnly ? "undrain" : "drain")}
              >
                {b.readOnly ? (
                  <PlayCircleIcon className="size-4" />
                ) : (
                  <PauseCircleIcon className="size-4" />
                )}
                {b.readOnly ? "Undrain" : "Drain"}
              </DropdownMenuItem>
            )}
            <DropdownMenuItem
              onSelect={() =>
                onAction(b.maintenance ? "unmaintenance" : "maintenance")
              }
            >
              <WrenchScrewdriverIcon className="size-4" />
              {b.maintenance ? "Clear maintenance" : "Flag for maintenance"}
            </DropdownMenuItem>
            <DropdownMenuSeparator />
            {b.enabled ? (
              <DropdownMenuItem
                variant="destructive"
                onSelect={() => onAction("disable")}
              >
                <NoSymbolIcon className="size-4" />
                Disable…
              </DropdownMenuItem>
            ) : (
              <DropdownMenuItem onSelect={() => onAction("enable")}>
                <PlayCircleIcon className="size-4" />
                Enable
              </DropdownMenuItem>
            )}
          </DropdownMenuContent>
        </DropdownMenu>
      </TableCell>
    </TableRow>
  );
}
