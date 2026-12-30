"use client";

import { RefreshButton } from "@/components/ui/RefreshButton";
import { EmptyTableRow } from "@/components/ui/EmptyState";
import { emptyReason } from "@/lib/emptyState";
import { useCallback, useMemo, useState } from "react";

import { useTableQuery } from "@/hooks/useTableUrl";
import { useServerFacets } from "@/hooks/useTableFacets";
import { choiceUpdate, PAGE_TABLE, parseChoice } from "@/lib/table/urlState";
import { flagParam, useUrlState, type UrlCodec } from "@/hooks/useUrlState";
import { useAuth } from "@/context/AuthContext";
import { isPlatformAdmin } from "@/constants/roles";
import { TenantName } from "@/components/features/TenantName";
import {
  DEFAULT_OPERATION_SCOPE,
  OPERATION_SCOPES,
  OPERATIONS_PARAM,
} from "@/lib/navigation/hrefs";
import {
  ExclamationTriangleIcon,
  QueueListIcon,
  XMarkIcon,
} from "@heroicons/react/24/outline";

import { LiveToggle } from "@/components/ui/LiveToggle";
import { liveState } from "@/lib/live";
import { PageHeader } from "@/components/layout/PageHeader";
import { Button } from "@/components/ui/button";
import { Segmented } from "@/components/ui/Segmented";
import { Badge } from "@/components/ui/badge";
import { ListPage } from "@/components/layout/templates/ListPage";
import { Skeleton } from "@/components/ui/Skeleton";
import { Switch } from "@/components/ui/switch";
import { TableToolbar } from "@/components/ui/TableToolbar";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
  SHOWN_IN_CARD,
} from "@/components/ui/table";
import { openableRow } from "@/components/ui/RecordDialog";
import { useDetailPanel, type DetailRowProps } from "@/hooks/useDetailPanel";
import { Timestamp } from "@/components/Timestamp";
import { ActorName } from "@/components/features/audit/ActorName";
import {
  CancelOperationButton,
  CollectionLink,
  OperationProgressBar,
  OperationPanel,
  STATUS_ICON,
  STATUS_TINT,
} from "@/components/features/operations/parts";
import type { Operation } from "@/gen/paladin/admin/v1/operation_service_pb";
import {
  OPERATIONS_POLL_MS,
  useOperations,
  type OpScope,
} from "@/hooks/useOperations";
import { errorMessage } from "@/hooks/errorContract";
import { adminOperationClient } from "@/lib/connect/client";
import { formatDuration } from "@/lib/format/duration";
import {
  OPERATION_FACETS,
  OP_STATUS_BADGE,
  isActive,
  objectCountLabel,
  operationElapsedMs,
  operationError,
  operationLabel,
  operationFacetCounts,
  operationMatches,
  operationColumns,
  operationProgress,
  operationStatus,
  operationTenant,
  outcomeLine,
  operationId,
} from "@/lib/operations";
import { T } from "@/lib/ui/typography";
import { cn } from "@/lib/utils";
import { TABLE_IDS } from "@/lib/preferences/tableIds";
import { exportColumns } from "@/lib/table/columns";
import { pagedCsvExport } from "@/lib/table/csv";

// /operations — the long-running work behind the console's batch actions, in
// more detail than the drawer has room for: who started it, how far it got,
// how long it took, and the tenant's as well as the user's own. Live, it asks
// again every few seconds while the tab is visible.

const SCOPES: { value: OpScope; label: string }[] = [
  { value: "mine", label: "Mine" },
  { value: "tenant", label: "Tenant" },
];
/** A platform admin's one more scope. */
const EVERY_TENANT: (typeof SCOPES)[number] = {
  value: "all",
  label: "All tenants",
};
const PLATFORM_SCOPES = [...SCOPES, EVERY_TENANT];

// The view is in the URL, so another page links to a list of failures.
const SCOPE_CODEC: UrlCodec<OpScope> = {
  read: (params) =>
    parseChoice(
      params.get(OPERATIONS_PARAM.scope),
      OPERATION_SCOPES,
      DEFAULT_OPERATION_SCOPE,
    ),
  write: (scope) =>
    choiceUpdate(scope, DEFAULT_OPERATION_SCOPE, OPERATIONS_PARAM.scope),
};
const FAILURES_CODEC = flagParam(OPERATIONS_PARAM.failures);

const COLUMNS = 7;
// Optional columns appear by the width of the table's card, most useful
// first; a phone's card shows the target and the start again.
const COL_TARGET = cn("hidden @2xl:table-cell", SHOWN_IN_CARD);
const COL_STARTED = cn("hidden @3xl:table-cell", SHOWN_IN_CARD);
const COL_DURATION = "hidden @4xl:table-cell";
const COL_STARTED_BY = "hidden @5xl:table-cell";
const SKELETON_ROWS = [0, 1, 2, 3];

export default function OperationsPage() {
  const { user } = useAuth();
  const platform = isPlatformAdmin(user?.roles ?? []);
  const [asked, setScope] = useUrlState(SCOPE_CODEC, DEFAULT_OPERATION_SCOPE);
  // A platform admin's link opened by anyone else lists what they may see.
  const scope = asked === "all" && !platform ? "tenant" : asked;
  const [includeDismissed, setIncludeDismissed] = useState(false);
  const [failuresOnly, setFailuresOnly] = useUrlState(FAILURES_CODEC, false);
  const [live, setLive] = useState(true);
  const [search, setSearch] = useTableQuery(PAGE_TABLE);
  // The open record is in the URL, so an open record's address links to it.
  // The row clicked stays at hand for one the list no longer holds.
  const linked = useDetailPanel();
  const [clicked, setClicked] = useState<Operation | null>(null);
  const [actionErr, setActionErr] = useState<string | null>(null);

  // The facets narrow the listing on the server, which counts them with its
  // first page.
  const facets = useServerFacets(
    OPERATION_FACETS,
    PAGE_TABLE,
    TABLE_IDS.operations,
  );
  const {
    operations,
    facetCounts,
    loading,
    error,
    hasMore,
    refresh,
    loadMore,
    fetchPage,
  } = useOperations({
    facets: facets.selection,
    failuresOnly,
    scope,
    includeDismissed,
    live,
  });
  const { controls: controlsFor } = facets;
  const facetControls = useMemo(
    () => controlsFor(operationFacetCounts(facetCounts)),
    [controlsFor, facetCounts],
  );
  const shown = useMemo(
    () => operations.filter((op) => operationMatches(op, search)),
    [operations, search],
  );
  // The header's labels and the export's text; durations as of this render.
  const columns = operationColumns(new Date());
  // Clearing marks the user's own list only (the server matches the
  // initiator), so it is offered on that list alone: on the tenant's, a clear
  // of someone else's operation would change nothing and say nothing.
  const mine = scope === "mine";
  const finished = operations.filter(
    (op) => !isActive(operationStatus(op)) && !op.dismissedAt,
  ).length;

  const cancel = useCallback(
    async (name: string) => {
      await adminOperationClient.cancelOperation({ name });
      await refresh();
    },
    [refresh],
  );
  const dismiss = useCallback(
    async (names: string[]) => {
      setActionErr(null);
      try {
        await adminOperationClient.dismissOperations({ names });
        await refresh();
      } catch (err) {
        setActionErr(errorMessage(err, "Clearing failed"));
      }
    },
    [refresh],
  );

  return (
    <>
      <ListPage
        header={
          <PageHeader
            title="Operations"
            description="Batch work started from the console — deletes, copies, tag updates, restores — as it runs and how it ended."
            showDefaultActions={false}
            actions={
              <>
                <LiveToggle
                  state={liveState({ live })}
                  onToggle={() => setLive((v) => !v)}
                  intervalMs={OPERATIONS_POLL_MS}
                />
                <RefreshButton onClick={() => void refresh()} busy={loading} />
                {mine ? (
                  <Button
                    variant="outline"
                    disabled={finished === 0}
                    onClick={() => void dismiss([])}
                  >
                    <XMarkIcon className="size-4" />
                    Clear finished
                  </Button>
                ) : null}
              </>
            }
          />
        }
        toolbar={
          <>
            <TableToolbar
              query={search}
              onQueryChange={setSearch}
              searchLabel="Search the operations"
              placeholder="Search by operation, collection, error…"
              facets={facetControls}
              savedFacets={facets.saved}
              count={{ shown: shown.length, total: operations.length }}
              csv={pagedCsvExport({
                name: TABLE_IDS.operations,
                columns: exportColumns(columns),
                shown,
                more: hasMore,
                fetchPage,
                view: (ops) => ops.filter((op) => operationMatches(op, search)),
              })}
            >
              <Segmented
                label="Whose"
                options={platform ? PLATFORM_SCOPES : SCOPES}
                value={scope}
                onChange={setScope}
              />
              <label className={cn(T.hint, "flex items-center gap-2")}>
                <Switch
                  checked={failuresOnly}
                  onCheckedChange={setFailuresOnly}
                  aria-label="With failures"
                />
                With failures
              </label>
              {mine ? (
                <label className={cn(T.hint, "flex items-center gap-2")}>
                  <Switch
                    checked={includeDismissed}
                    onCheckedChange={setIncludeDismissed}
                    aria-label="Show cleared"
                  />
                  Show cleared
                </label>
              ) : null}
            </TableToolbar>

            {error || actionErr ? (
              <div className="flex items-start gap-2 rounded-md border border-destructive/40 bg-destructive/10 p-3 text-sm text-destructive">
                <ExclamationTriangleIcon className="mt-0.5 size-4 shrink-0" />
                <span>{error ?? actionErr}</span>
              </div>
            ) : null}
          </>
        }
        footer={
          hasMore ? (
            <div className="flex justify-center">
              <Button
                variant="outline"
                size="sm"
                onClick={() => void loadMore()}
                disabled={loading}
              >
                Load more
              </Button>
            </div>
          ) : null
        }
      >
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead>{columns.operation.header}</TableHead>
              <TableHead className={COL_TARGET}>
                {columns.target.header}
              </TableHead>
              <TableHead className="min-w-40">
                {columns.status.header}
              </TableHead>
              <TableHead className={COL_STARTED_BY}>
                {columns.startedBy.header}
              </TableHead>
              <TableHead className={COL_STARTED}>
                {columns.started.header}
              </TableHead>
              <TableHead className={COL_DURATION}>
                {columns.duration.header}
              </TableHead>
              <TableHead className="w-16">
                <span className="sr-only">{columns.actions.header}</span>
              </TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {loading && operations.length === 0 ? (
              SKELETON_ROWS.map((i) => (
                <TableRow key={`s-${i}`}>
                  <TableCell colSpan={COLUMNS} className="py-3">
                    <Skeleton className="h-7 w-full" />
                  </TableCell>
                </TableRow>
              ))
            ) : error ? (
              // Not "no operations" — unknown. An empty table would read as
              // "nothing is running" while a batch very possibly is.
              <TableRow>
                <TableCell
                  colSpan={COLUMNS}
                  className="h-40 text-center text-sm text-muted-foreground"
                >
                  The operations could not be read — this list is unknown, not
                  empty.
                </TableCell>
              </TableRow>
            ) : shown.length === 0 ? (
              <EmptyTableRow
                colSpan={COLUMNS}
                icon={QueueListIcon}
                what="operations"
                reason={emptyReason({
                  filtered:
                    operations.length > 0 || facets.active > 0 || failuresOnly,
                })}
              />
            ) : (
              shown.map((op) => (
                <OperationRow
                  key={op.name}
                  op={op}
                  canDismiss={mine}
                  onCancel={cancel}
                  onDismiss={() => dismiss([op.name])}
                  onOpen={() => {
                    setClicked(op);
                    linked.open(op.name);
                  }}
                  linkedProps={linked.rowProps(op.name)}
                />
              ))
            )}
          </TableBody>
        </Table>
      </ListPage>

      <OperationPanel
        op={
          // The record follows the live list, so an open one keeps moving.
          linked.openId
            ? (operations.find((o) => o.name === linked.openId) ??
              (clicked?.name === linked.openId ? clicked : null))
            : null
        }
        onClose={linked.close}
        onRetried={() => void refresh()}
      />
    </>
  );
}

function OperationRow({
  op,
  canDismiss,
  onCancel,
  onDismiss,
  onOpen,
  linkedProps,
}: {
  op: Operation;
  canDismiss: boolean;
  onCancel: (name: string) => Promise<void>;
  onDismiss: () => Promise<void>;
  onOpen: () => void;
  linkedProps: DetailRowProps;
}) {
  const status = operationStatus(op);
  const badge = OP_STATUS_BADGE[status];
  const Icon = STATUS_ICON[status];
  const progress = operationProgress(op);
  const elapsed = operationElapsedMs(op, new Date());
  const outcome = outcomeLine(op);
  // Named only on another tenant's, in the list that mixes them.
  const tenantId = operationTenant(op);
  const failure = operationError(op);
  const active = isActive(status);
  const [cancelErr, setCancelErr] = useState<string | null>(null);
  const row = openableRow(onOpen);

  return (
    <TableRow
      {...row}
      {...linkedProps}
      aria-label={`${operationLabel(op)}, ${badge.label}`}
      className={cn(
        row.className,
        status === "failed" && "bg-destructive/5",
        status === "partial" && "bg-warning/5",
      )}
    >
      {/* What it is and which one: the state is the icon's shape and colour,
          and the status column's words. */}
      <TableCell>
        <div className="flex items-start gap-2">
          <Icon
            aria-hidden
            className={cn(
              "mt-0.5 size-4 shrink-0",
              STATUS_TINT[status],
              status === "running" && "animate-spin",
            )}
          />
          <div className="min-w-0">
            <p className="font-medium">{operationLabel(op)}</p>
            <p className={cn(T.hint, "flex items-center gap-1.5")}>
              <span
                className="block max-w-24 truncate font-mono @xl:max-w-40"
                title={op.name}
              >
                {operationId(op)}
              </span>
              {tenantId ? (
                <>
                  <span aria-hidden>·</span>
                  <span>
                    in <TenantName tenantId={tenantId} />
                  </span>
                </>
              ) : null}
              {op.dismissedAt ? (
                <>
                  <span aria-hidden>·</span>
                  <span>cleared</span>
                </>
              ) : null}
            </p>
          </div>
        </div>
      </TableCell>
      <TableCell className={cn(COL_TARGET, "whitespace-normal")}>
        {op.target ? (
          <div className="space-y-0.5">
            <p className="flex flex-wrap items-center gap-x-1.5">
              <CollectionLink name={op.target.collection} />
              {op.target.destination ? (
                <>
                  <span aria-hidden>→</span>
                  <CollectionLink name={op.target.destination} />
                </>
              ) : null}
            </p>
            <p className={T.hint}>{objectCountLabel(op.target.objectCount)}</p>
          </div>
        ) : (
          <span className="text-muted-foreground">—</span>
        )}
      </TableCell>
      <TableCell className="whitespace-normal">
        <div className="space-y-1">
          <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
            <Badge variant={badge.variant}>{badge.label}</Badge>
            {outcome ? <span className={T.hint}>{outcome}</span> : null}
          </div>
          {progress && active ? (
            <OperationProgressBar progress={progress} />
          ) : null}
          {failure ? (
            <p className="line-clamp-2 text-xs text-destructive">
              {failure}
              {progress
                ? ` — reached at least ${progress.processed} of ${progress.total}`
                : ""}
            </p>
          ) : null}
          {cancelErr ? (
            <p className="text-xs text-destructive">{cancelErr}</p>
          ) : null}
        </div>
      </TableCell>
      <TableCell className={cn(COL_STARTED_BY, "whitespace-normal break-all")}>
        {op.initiatorSubject ? (
          <ActorName
            subject={op.initiatorSubject}
            tenantId={op.initiatorTenantId}
          />
        ) : (
          <span className="text-muted-foreground">—</span>
        )}
      </TableCell>
      <TableCell
        className={cn(
          T.codeSmall,
          COL_STARTED,
          "whitespace-nowrap text-muted-foreground",
        )}
      >
        {op.createdAt ? <Timestamp ts={op.createdAt} /> : "—"}
      </TableCell>
      <TableCell className={cn(COL_DURATION, "tabular-nums")}>
        {elapsed !== null ? formatDuration(elapsed) : "—"}
      </TableCell>
      <TableCell className="text-right">
        {active ? (
          <CancelOperationButton
            op={op}
            onCancel={onCancel}
            onError={setCancelErr}
          />
        ) : canDismiss && !op.dismissedAt ? (
          <Button
            variant="ghost"
            size="icon"
            className="size-7 text-muted-foreground"
            aria-label={`Clear ${operationLabel(op)}`}
            title="Clear from your list"
            onClick={() => void onDismiss()}
          >
            <XMarkIcon className="size-4" />
          </Button>
        ) : null}
      </TableCell>
    </TableRow>
  );
}
