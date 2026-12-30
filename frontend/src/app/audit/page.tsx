"use client";

import { PAGE_NAME } from "@/lib/navigation/sections";
import { RefreshButton } from "@/components/ui/RefreshButton";
import { ListPage } from "@/components/layout/templates/ListPage";
import { useDetailPanel } from "@/hooks/useDetailPanel";
import { useCallback, useMemo, useRef, useState } from "react";
import { useDebouncedValue } from "@/hooks/useDebouncedValue";
import {
  ArrowDownTrayIcon,
  ExclamationTriangleIcon,
} from "@heroicons/react/24/outline";

import { LiveToggle } from "@/components/ui/LiveToggle";
import { liveState } from "@/lib/live";
import { PageHeader } from "@/components/layout/PageHeader";
import { useAuditLogs } from "@/hooks/useAuditLogs";
import { auditExportFilter, auditListFilter } from "@/lib/auditFilter";
import { ANY_TIME } from "@/lib/auditWindow";
import { formatCount } from "@/lib/format/locale";
import { useAuditWindow } from "@/hooks/useAuditWindow";
import { textParam, useUrlState } from "@/hooks/useUrlState";
import { useAuditStream } from "@/hooks/useAuditStream";
import { ExportAuditLogDialog } from "./ExportAuditLogDialog";

import { Button } from "@/components/ui/button";
import { useTableSort } from "@/hooks/useTableSort";
import { useTableQuery } from "@/hooks/useTableUrl";
import { useServerFacets } from "@/hooks/useTableFacets";
import { AUDIT_FACETS, auditFacetCounts } from "@/lib/auditFacets";
import { PAGE_TABLE } from "@/lib/table/urlState";
import { AUDIT_ORDER_FIELDS, type AuditOrderField } from "@/lib/auditOrder";
import { TableToolbar } from "@/components/ui/TableToolbar";
import { T } from "@/lib/ui/typography";
import { TableScope } from "@/components/ui/TableScope";
import { AuditLogTable } from "@/components/features/audit/AuditLogTable";
import { AuditWhen } from "@/components/features/audit/AuditWhen";
import {
  ActorChip,
  PeopleNamed,
} from "@/components/features/audit/ActorFilter";
import {
  AUDIT_ENTRY_TABS,
  AuditEntryPanel,
} from "@/components/features/audit/AuditEntryPanel";
import { TABLE_IDS } from "@/lib/preferences/tableIds";

/** This list's id in the user's table preferences. */
const TABLE_ID = TABLE_IDS.audit;

// /audit — read-only view of admin/v1.AuditLogService.ListAuditLog.
//
// The previous page targeted a legacy HTTP-style payload (method/path/
// httpStatus/logType) that the backend stopped emitting; the table has
// been rebuilt around the live AuditLogEntry shape (action / actor /
// resource / error). The search box, the actor and the time range are the
// server's CEL `filter`, applied to every page it reads, so it reaches
// entries not loaded yet; Load more pages on through the matches.

/** Entries a page of the log holds. */
const AUDIT_PAGE_SIZE = 100;

/** Says the server is still looking; a search that finds nothing is slowest. */
const SEARCHING = "Searching the log…";

/** The address's name for the one actor shown. */
const ACTOR_PARAM = textParam("actor");

export default function AuditPage() {
  const [search, setSearch] = useTableQuery(PAGE_TABLE);
  const debouncedSearch = useDebouncedValue(search);
  const [actor, setActor] = useUrlState(ACTOR_PARAM, "");
  // Of a person picked by name, whose entries may not have loaded yet.
  const [picked, setPicked] = useState({ subject: "", tenantId: "" });
  const when = useAuditWindow();
  const { bounds } = when;
  const view = useMemo(
    () => ({ search: debouncedSearch, actor, ...bounds }),
    [debouncedSearch, actor, bounds],
  );
  // Sorted on the server: the log loads a page at a time, so a sort in the
  // browser would order only what has loaded. A new sort starts over.
  const { sort, toggleSort } = useTableSort<AuditOrderField>(undefined, {
    url: PAGE_TABLE,
    tableId: TABLE_ID,
    columns: AUDIT_ORDER_FIELDS,
  });
  // The facets narrow the log on the server, which counts them with its
  // first page.
  const facets = useServerFacets(AUDIT_FACETS, PAGE_TABLE, TABLE_ID);
  const {
    entries,
    facetCounts,
    loading,
    error,
    failure,
    nextCursor,
    refresh,
    loadMore,
  } = useAuditLogs(
    AUDIT_PAGE_SIZE,
    auditListFilter(view),
    "",
    sort,
    facets.selection,
  );
  const { controls: controlsFor } = facets;
  const facetControls = useMemo(
    () => controlsFor(auditFacetCounts(facetCounts)),
    [controlsFor, facetCounts],
  );

  // Live feed — SSE events are an invalidation signal, not a data source:
  // each push triggers a trailing-debounced refresh() so a burst of audit
  // rows costs one ListAuditLog, and the full entry (incl. before/after)
  // flows through the same RPC path as a manual refresh.
  // Row-click detail (GetAuditLogEntry by id) + header-triggered export.
  // The open entry and its tab are in the URL, so an open entry's address
  // links to it; it opens beside the log, which stays where it was.
  const detail = useDetailPanel(AUDIT_ENTRY_TABS);
  const [exportOpen, setExportOpen] = useState(false);

  const [live, setLive] = useState(true);
  const refreshTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const onStreamEvent = useCallback(() => {
    if (refreshTimer.current) return;
    refreshTimer.current = setTimeout(() => {
      refreshTimer.current = null;
      void refresh();
    }, 800);
  }, [refresh]);
  const { connected } = useAuditStream(live, onStreamEvent);

  const filtered = Boolean(
    search || actor || when.value.span !== "any" || facets.active,
  );
  const clearFilters = () => {
    setSearch("");
    setActor("");
    when.set(ANY_TIME);
    facets.clear();
  };
  // A search that has not been asked yet, or not answered: the entries on
  // screen, or their absence, say nothing about it.
  const searching =
    search !== debouncedSearch || (loading && entries.length === 0 && filtered);

  const actorTenant =
    picked.subject === actor
      ? picked.tenantId
      : (entries.find((e) => e.actorSubject === actor)?.actorTenantId ?? "");
  // A span back from now moves with a refresh, and is then a new read.
  const refreshNow = () => {
    if (!when.renew()) void refresh();
  };

  return (
    <TableScope id={TABLE_ID} sort={sort}>
      <ListPage
        header={
          <PageHeader
            title={PAGE_NAME.audit}
            description="Every change made through the control plane, refused ones included, and what the server checks and sets up at startup. Entries are only ever added."
            showDefaultActions={false}
            actions={
              <>
                <LiveToggle
                  state={liveState({ live, connected })}
                  onToggle={() => setLive((v) => !v)}
                />
                <RefreshButton onClick={refreshNow} busy={loading} />
                <Button variant="outline" onClick={() => setExportOpen(true)}>
                  <ArrowDownTrayIcon className="size-4" />
                  Export
                </Button>
              </>
            }
          />
        }
        toolbar={
          <>
            <TableToolbar
              query={search}
              onQueryChange={setSearch}
              searchLabel="Filter the audit log"
              placeholder="Filter by action, actor, resource, client, request id…"
              facets={facetControls}
              savedFacets={facets.saved}
            >
              <AuditWhen
                value={when.value}
                bounds={bounds}
                onChange={when.set}
              />
              {actor ? (
                <ActorChip
                  subject={actor}
                  tenantId={actorTenant}
                  onClear={() => setActor("")}
                />
              ) : null}
              <span className={T.hint} role="status">
                {searching
                  ? SEARCHING
                  : `${formatCount(entries.length)} loaded${nextCursor ? " · more available" : ""}`}
              </span>
            </TableToolbar>
            <PeopleNamed
              text={debouncedSearch}
              onPick={(person) => {
                setPicked(person);
                setActor(person.subject);
                setSearch("");
              }}
            />

            {error && entries.length > 0 && (
              <div className="flex items-start gap-2 rounded-md border border-destructive/40 bg-destructive/10 p-3 text-sm text-destructive">
                <ExclamationTriangleIcon className="mt-0.5 size-4 shrink-0" />
                <span>Not refreshed: {error}</span>
                <Button
                  size="xs"
                  variant="outline"
                  onClick={() => void refresh()}
                >
                  Retry
                </Button>
              </div>
            )}
          </>
        }
        footer={
          nextCursor && (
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
          )
        }
      >
        <AuditLogTable
          entries={entries}
          loading={loading}
          error={
            error
              ? {
                  what: "Audit entries",
                  reason: error,
                  error: failure,
                  onRetry: () => void refresh(),
                }
              : null
          }
          filtered={filtered}
          onClearFilters={clearFilters}
          sort={sort}
          onSort={toggleSort}
          onOpen={(id) => detail.open(id)}
          onActor={setActor}
          rowProps={detail.rowProps}
        />
      </ListPage>

      <AuditEntryPanel
        entryId={detail.openId}
        tab={detail.tab}
        onTabChange={detail.setTab}
        onClose={detail.close}
      />
      <ExportAuditLogDialog
        open={exportOpen}
        onOpenChange={setExportOpen}
        shown={auditExportFilter(view, facets.selection)}
      />
    </TableScope>
  );
}
