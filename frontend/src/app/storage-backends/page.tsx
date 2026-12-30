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
// the row's menu or the bulk bar; draining and disabling ask first.

import { RowMenu } from "@/components/ui/RowMenu";
import { RefreshButton } from "@/components/ui/RefreshButton";
import { usePageAction } from "@/context/ActionsContext";
import { CREATE_ACTION } from "@/lib/paletteActions";
import { ListBody, ListPage } from "@/components/layout/templates/ListPage";
import { emptyReason } from "@/lib/emptyState";
import React, {
  Fragment,
  useCallback,
  useEffect,
  useId,
  useMemo,
  useState,
} from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import {
  ArrowTopRightOnSquareIcon,
  BoltIcon,
  CloudIcon,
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
import { UNDECLARED_HINT, UNDECLARED_LABEL } from "./configEntry";
import { connectivityNotice } from "./connectivity";
import { backendHref } from "@/lib/navigation/hrefs";
import { STORAGE_KIND_LABELS } from "@/lib/storageKind";
import { useNotification } from "@/components/ui/Notification";
import { TableToolbar } from "@/components/ui/TableToolbar";
import { HelpTip } from "@/components/ui/HelpTip";
import { SortableHead } from "@/components/ui/SortHeader";
import { useTableSort } from "@/hooks/useTableSort";
import { useTableQuery } from "@/hooks/useTableUrl";
import { PAGE_TABLE } from "@/lib/table/urlState";
import { sortRows, type SortAccessors } from "@/lib/table/view";
import { SelectionBar } from "@/components/ui/SelectionBar";
import { Separator } from "@/components/ui/separator";

import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Badge } from "@/components/ui/badge";
import {
  DropdownMenuItem,
  DropdownMenuSeparator,
} from "@/components/ui/dropdown-menu";
import {
  SHOWN_IN_CARD,
  Table,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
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
import {
  ACTION_TEXT,
  applies,
  BULK_GROUPS,
  bulkOutcome,
  type Action,
} from "./backendActions";
import {
  BackendStateConfirm,
  isAsked,
  type AskedAction,
} from "./BackendStateConfirm";
import { T } from "@/lib/ui/typography";
import { cn } from "@/lib/utils";
import { TABLE_IDS } from "@/lib/preferences/tableIds";

/** The one verb a backend is added by, from the button to the toast. */
const REGISTER_LABEL = "Register backend";

/** This list's id in the user's table preferences. */
const TABLE_ID = TABLE_IDS.storageBackends;

// Checkbox, backend, storage, region, state, health, menu.
const COLUMN_COUNT = 7;
// Trails the search box so a refetch does not fire per keystroke.
const SEARCH_DEBOUNCE_MS = 300;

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
    testBackend,
    setBackendEnabled,
    setBackendReadOnly,
    setBackendMaintenance,
    error: listError,
    failure,
  } = useBackends({ filter: searchFilter(debouncedSearch) });
  const { showNotification } = useNotification();
  const router = useRouter();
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
  // The change being asked about, with the backends as they were when it was
  // chosen: their resourceVersion guards against one changed since.
  const [asked, setAsked] = useState<{
    action: AskedAction;
    targets: readonly StorageBackend[];
    /** Selected backends the action would not change; null from a row. */
    skipped: number | null;
  } | null>(null);
  const [createOpen, setCreateOpen] = useState(false);
  // The palette offers the create while this page is on screen.
  usePageAction({
    id: CREATE_ACTION.storageBackend,
    label: REGISTER_LABEL,
    description: "An S3-compatible storage target",
    icon: PlusIcon,
    category: "create",
    perform: () => setCreateOpen(true),
  });

  useEffect(() => {
    const t = setTimeout(() => setDebouncedSearch(search), SEARCH_DEBOUNCE_MS);
    return () => clearTimeout(t);
  }, [search]);

  const call = useCallback(
    (b: StorageBackend, action: Action) => {
      const { backendId: id, resourceVersion: version } = b;
      switch (action) {
        case "enable":
          return setBackendEnabled(id, true, version);
        case "disable":
          return setBackendEnabled(id, false, version);
        case "drain":
          return setBackendReadOnly(id, true, version);
        case "undrain":
          return setBackendReadOnly(id, false, version);
        case "maintenance":
          return setBackendMaintenance(id, true, version);
        case "unmaintenance":
          return setBackendMaintenance(id, false, version);
      }
    },
    [setBackendEnabled, setBackendReadOnly, setBackendMaintenance],
  );

  const changeOne = useCallback(
    async (b: StorageBackend, action: Action) => {
      setBusyId(b.backendId);
      try {
        await call(b, action);
        showNotification({
          type: "success",
          title: ACTION_TEXT[action].done,
          message: b.backendId,
        });
      } finally {
        setBusyId(null);
      }
    },
    [call, showNotification],
  );

  // A change made without a question has no dialog to keep the refusal in.
  const runRow = async (b: StorageBackend, action: Action) => {
    try {
      await changeOne(b, action);
    } catch (err) {
      showNotification({
        type: "error",
        title: `${ACTION_TEXT[action].item} failed: ${b.backendId}`,
        message: errorMessage(err),
      });
    }
  };

  const testRow = async (b: StorageBackend) => {
    setBusyId(b.backendId);
    try {
      const res = await testBackend(b.backendId);
      showNotification(connectivityNotice(b.backendId, res));
      void refetch();
    } catch (err) {
      showNotification({
        type: "error",
        title: `Connectivity test failed: ${b.backendId}`,
        message: errorMessage(err),
      });
    } finally {
      setBusyId(null);
    }
  };

  const clearSelection = useCallback(() => setSelected(new Set()), []);

  const toggleSelect = (id: string, on: boolean) =>
    setSelected((prev) => {
      const next = new Set(prev);
      if (on) next.add(id);
      else next.delete(id);
      return next;
    });

  const changeMany = useCallback(
    async (
      action: Action,
      targets: readonly StorageBackend[],
      skipped: number,
    ) => {
      setBulkBusy(true);
      // allSettled so one refusal (disabling the default backend, say) does
      // not abort the rest; each refused backend is reported with its reason.
      const results = await Promise.allSettled(
        targets.map((b) => call(b, action)),
      );
      const refused = results.flatMap((r, i) =>
        r.status === "rejected"
          ? [`${targets[i].backendId}: ${errorMessage(r.reason)}`]
          : [],
      );
      setBulkBusy(false);
      showNotification({
        type: refused.length > 0 ? "error" : "success",
        title: bulkOutcome(
          action,
          targets.length - refused.length,
          refused.length,
          skipped,
        ),
        message: refused.length > 0 ? refused.join("; ") : undefined,
      });
      clearSelection();
      void refetch();
    },
    [call, clearSelection, refetch, showNotification],
  );

  const startBulk = (action: Action) => {
    const chosen = backends.filter((b) => selected.has(b.backendId));
    const targets = chosen.filter((b) => applies(b, action));
    const skipped = chosen.length - targets.length;
    if (targets.length === 0) {
      showNotification({
        type: "info",
        title: "Nothing changed",
        message: "No selected backend is in a state this action changes.",
      });
    } else if (isAsked(action)) setAsked({ action, targets, skipped });
    else void changeMany(action, targets, skipped);
  };

  // The same function while its question is open, whatever else renders:
  // ConfirmModal keeps a refusal against the handler that met it.
  const confirmAsked = useCallback(async () => {
    if (!asked) return;
    const { action, targets, skipped } = asked;
    if (skipped === null) await changeOne(targets[0], action);
    else await changeMany(action, targets, skipped);
  }, [asked, changeMany, changeOne]);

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
              title="Storage backends"
              description="Physical S3-compatible targets. Buckets and tenants bind here."
              showDefaultActions={false}
              actions={
                <>
                  <ViewModeSwitcher value={view} onChange={setView} />
                  <Button onClick={() => setCreateOpen(true)}>
                    <PlusIcon className="size-4" />
                    {REGISTER_LABEL}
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
                <RefreshButton onClick={() => void refetch()} busy={loading} />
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
                after={<HelpTip topic="backendState" />}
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
                    error: failure,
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
                onTest={() => void testRow(b)}
                onAction={(action) =>
                  isAsked(action)
                    ? setAsked({ action, targets: [b], skipped: null })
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

      {asked && (
        <BackendStateConfirm
          action={asked.action}
          targets={asked.targets}
          onClose={() => setAsked(null)}
          onConfirm={confirmAsked}
        />
      )}

      <BackendRegisterDialog
        open={createOpen}
        onOpenChange={setCreateOpen}
        createBackend={createBackend}
        // Its page offers the connectivity test, and says what the server's
        // configuration still needs before a bucket can go on it.
        onRegistered={(b) => router.push(backendHref(b.backendId))}
      />
    </TableScope>
  );
}

function BackendRow({
  backend: b,
  selected,
  busy,
  onSelect,
  onTest,
  onAction,
}: {
  backend: StorageBackend;
  selected: boolean;
  busy: boolean;
  onSelect: (on: boolean) => void;
  onTest: () => void;
  onAction: (action: Action) => void;
}) {
  const detailHref = backendHref(b.backendId);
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

      <TableCell className={cn("hidden @2xl:table-cell", SHOWN_IN_CARD)}>
        {/* One block, so a card sets the two lines under each other. */}
        <div>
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
            // Wraps in the width the column has; an address cut short hides the
            // part that tells two of them apart.
            className="font-mono text-xs break-all text-muted-foreground"
          >
            {b.endpoint || "—"}
          </div>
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
          {!b.declared && (
            <Badge variant="outline" title={UNDECLARED_HINT}>
              {UNDECLARED_LABEL}
            </Badge>
          )}
        </div>
      </TableCell>

      {/* What the last probes found: connectivity (advisory, does not gate
          ops) and the S3 features Paladin uses (ADR-0026). The features
          badge appears only when they need a look: "Compatible" beside the
          kind's "S3-compatible" read as the same fact twice, and widened the
          table to say nothing. The detail page always shows it. */}
      <TableCell className={cn("hidden @lg:table-cell", SHOWN_IN_CARD)}>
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
        <RowMenu label={`Actions for ${b.backendId}`} busy={busy}>
          <DropdownMenuItem asChild>
            <Link href={detailHref}>
              <ArrowTopRightOnSquareIcon className="size-4" />
              Open backend
            </Link>
          </DropdownMenuItem>
          <DropdownMenuItem onSelect={onTest}>
            <BoltIcon className="size-4" />
            Test connectivity
          </DropdownMenuItem>
          <DropdownMenuSeparator />
          {b.enabled && (
            <StateItem
              action={b.readOnly ? "undrain" : "drain"}
              icon={b.readOnly ? PlayCircleIcon : PauseCircleIcon}
              onAction={onAction}
            />
          )}
          <StateItem
            action={b.maintenance ? "unmaintenance" : "maintenance"}
            icon={WrenchScrewdriverIcon}
            onAction={onAction}
          />
          <DropdownMenuSeparator />
          <StateItem
            action={b.enabled ? "disable" : "enable"}
            icon={b.enabled ? NoSymbolIcon : PlayCircleIcon}
            variant={b.enabled ? "destructive" : "default"}
            onAction={onAction}
          />
        </RowMenu>
      </TableCell>
    </TableRow>
  );
}

/** A state change in the row's menu, with what it does under its name. */
function StateItem({
  action,
  icon: Icon,
  variant,
  onAction,
}: {
  action: Action;
  icon: typeof PlayCircleIcon;
  variant?: "default" | "destructive";
  onAction: (action: Action) => void;
}) {
  const effectId = useId();
  const { item, effect } = ACTION_TEXT[action];
  return (
    <DropdownMenuItem
      variant={variant}
      className="items-start"
      aria-label={item}
      aria-describedby={effectId}
      onSelect={() => onAction(action)}
    >
      <Icon className="mt-0.5 size-4" />
      <span>
        <span className="block">{item}</span>
        <span id={effectId} className={T.hint}>
          {effect}
        </span>
      </span>
    </DropdownMenuItem>
  );
}
