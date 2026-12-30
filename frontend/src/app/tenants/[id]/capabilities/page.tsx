"use client";

import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { RowMenu } from "@/components/ui/RowMenu";
import { RefreshButton } from "@/components/ui/RefreshButton";
import { usePageAction } from "@/context/ActionsContext";
import { CREATE_ACTION } from "@/lib/paletteActions";
import { HelpTip } from "@/components/ui/HelpTip";
import { useTenantChangesBlocked } from "../tenant-context";
import { Fragment, useMemo, useState } from "react";
import { useInfiniteQuery } from "@tanstack/react-query";
import {
  ChevronDownIcon,
  EyeIcon,
  KeyIcon,
  PlusIcon,
  TrashIcon,
} from "@heroicons/react/24/outline";

import { Card } from "@/components/ui/Card";
import { Button } from "@/components/ui/button";
import { EmptyTableRow } from "@/components/ui/EmptyState";
import { TableToolbar } from "@/components/ui/TableToolbar";
import { Badge } from "@/components/ui/badge";
import { Skeleton } from "@/components/ui/Skeleton";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { Select } from "@/components/ui/Select";
import { useNotification } from "@/components/ui/Notification";
import { useTenant } from "../tenant-context";
import { IssueCapabilityDialog } from "./IssueCapabilityDialog";
import { CapabilityDetailsPanel } from "./CapabilityDetailsPanel";
import { useDetailPanel } from "@/hooks/useDetailPanel";
import { openableRow } from "@/components/ui/RecordDialog";
import { RevokeCapabilityDialog } from "@/components/features/capabilities/RevokeCapabilityDialog";
import { RevokeCapabilityItem } from "@/components/features/capabilities/RevokeCapabilityItem";
import {
  labelBreakPieces,
  objectGrantLabel,
} from "@/lib/capability/objectResource";
import { RevokeRunDialog } from "./RevokeRunDialog";
import { RevokeBiscuitCopyDialog } from "./RevokeBiscuitCopyDialog";
import { BiscuitCopyUsageDialog } from "./BiscuitCopyUsageDialog";
import {
  ANY_PRINCIPAL_KIND,
  PRINCIPAL_KIND_FILTER_OPTIONS,
  SPEND_DIGITS,
  principalKindLabel,
} from "./_constants";
import { capabilityStatus } from "@/lib/capability/disposition";
import { requestLimit } from "@/lib/capability/ceilings";
import { CAPABILITY_FACETS, dispositionsFor } from "@/lib/capabilityLifecycle";
import { isUuid } from "@/lib/resources/tenant-resolve";
import { FACET_COUNTING, activeFacets } from "@/lib/table/facets";
import {
  LIFECYCLE_FACET_ID,
  showsActiveOnly,
  type Lifecycle,
} from "@/lib/table/lifecycle";
import {
  lifecycleEmpty,
  type LifecycleEmpty,
} from "@/lib/table/lifecycleEmpty";
import { PAGE_TABLE } from "@/lib/table/urlState";
import { useServerFacets } from "@/hooks/useTableFacets";
import { useTableQuery } from "@/hooks/useTableUrl";
import { budgetLimit, budgetUnit } from "@/lib/format/budgetCeiling";
import { capabilityClient } from "@/lib/connect/client";
import { type CapabilityUsage } from "@/lib/queries/details";
import { leaseSummary } from "@/lib/capabilityLease";
import Link from "next/link";
import { cn } from "@/lib/utils";
import { CAPABILITY_SESSION_PARAM, capabilityGrant } from "@/lib/oauthGrants";
import { CAPABILITY_RUN_PARAM } from "@/lib/capabilityRun";
import { textParam, useUrlState, type UrlCodec } from "@/hooks/useUrlState";
import { T } from "@/lib/ui/typography";
import type {
  Capability,
  CapabilityLease,
} from "@/gen/paladin/admin/v1/capability_service_pb";
import { SortOrder } from "@/gen/paladin/common/v1/pagination_pb";
import { ABSTRACT_UNIT_CODE, formatMoney } from "@/lib/format/money";
import { isAbortError, errorMessage } from "@/hooks/errorContract";
import { useDebouncedValue } from "@/hooks/useDebouncedValue";
import { Timestamp } from "@/components/Timestamp";
import { ListLoadError } from "@/components/ui/ListLoadError";

// Where the list's query key holds its tenant.
const CAPABILITIES_TENANT_INDEX = 1;

/** The OAuth session the list is narrowed to, from a grant's link. */
const SESSION_FILTER = textParam(CAPABILITY_SESSION_PARAM);
/** The agent run the list is narrowed to, from a capability's run. */
const RUN_FILTER = textParam(CAPABILITY_RUN_PARAM);
/** The kind of principal the list is narrowed to; every kind is left out. */
const KIND_PARAM = "kind";
const KIND_FILTER: UrlCodec<string> = {
  read: (params) =>
    PRINCIPAL_KIND_FILTER_OPTIONS.find(
      (o) => o.value === params.get(KIND_PARAM),
    )?.value ?? ANY_PRINCIPAL_KIND,
  write: (kind) => ({
    [KIND_PARAM]: kind === ANY_PRINCIPAL_KIND ? null : kind,
  }),
};
const ACTIVE_STATE: Lifecycle = "active";
// The facet is not counted: the listing pages, and a count would take a read
// of every page.
const NO_COUNTS = new Map();
/** Keeps the revoke dialog closed. */
const NO_CAPABILITIES: readonly Capability[] = [];

// Per-capability usage keyed by capability id.
type UsageMap = Map<string, CapabilityUsage>;
const EMPTY_USAGE: UsageMap = new Map();
// The leases the page's active capabilities hold, keyed by capability id: a
// capability holding none has no entry.
type LeaseMap = Map<string, CapabilityLease>;
const EMPTY_LEASES: LeaseMap = new Map();

// Optional columns appear by the width of the table's card, not the viewport:
// the sidebar takes a fixed share of the window, so a viewport breakpoint
// showed every column on a card too narrow for them and pushed Status and the
// actions menu past its right edge. Least useful column goes first; below @xl
// the ID itself truncates to a prefix, with the full id in its tooltip.
const COL_AUDIENCE = "hidden @2xl:table-cell";
const COL_EXPIRES = "hidden @3xl:table-cell";
const COL_USAGE = "hidden @4xl:table-cell";
const COL_ISSUED = "hidden @6xl:table-cell";
// Every header column, hidden ones included: a full-width row must span them all.
const COLUMN_COUNT = 9;

/** Capabilities per page of the list; Load more reads the next. */
const CAPABILITIES_PAGE_SIZE = 100;

// /capabilities — agent-runtime authorisation primitive.
//
// A capability is a short-lived, signed JWT that delegates a narrow
// slice of the operator's authority to an agent / service. Caveats
// pin the principal, allowed ops, resource scope, expiry, optional
// budget. The CapabilityService Issue/List/Revoke surface lives on
// the admin plane.
//
// This page is the operator surface:
//
//   • List — the tenant's capabilities, newest first, the active ones
//     until the filter asks for expired or revoked too; a principal
//     kind and a subject narrow it.
//   • Issue   — opens a dialog that builds CapabilityServiceIssue
//     Request {subject, audience, caveats, ttl}. The compact JWT is
//     returned exactly once and shown in a "save now" reveal panel.
//   • Revoke — single-row action; cascade-children flag is exposed
//     under "Advanced" for revoking a delegation tree.
//   • Revoke a copy — under Biscuit copies in the header: the operator
//     pastes one copy of a capability's Biscuit, which no list holds, and
//     only that copy and the copies narrowed from it stop working.
//   • Check a copy's usage — beside it: the limits narrowed onto
//     a pasted copy, and what has been used against each.
//
// Delegate is intentionally NOT exposed in the operator UI. Delegation
// is an agent-side flow (the agent narrows its own capability when
// spawning a sub-agent); building a Delegate form from the admin
// console invites copy-pasting parent capability ids and producing
// confusing trees. If/when an explicit delegation surface is needed
// we can add a per-row "Delegate" action.

export default function CapabilitiesPage() {
  const changesBlocked = useTenantChangesBlocked();
  // tenantId comes from the URL (TenantLayout). Legacy /capabilities
  // pulled it from useScope() so the page only listed caps issued
  // under the signed-in tenant; the new path lets platform-admins
  // browse + issue + revoke for any tenant by navigating in.
  const tenant = useTenant();
  const tenantId = tenant.tenantId;
  const { showNotification } = useNotification();

  // ── filters ─────────────────────────────────────────────────────────
  // List takes the tenant alone; the kind, the subject and the statuses
  // narrow it. Each is part of the query key, so changing one lists again.
  // All of them are in the URL, so a narrowed list is a link and the browser's
  // Back button keeps it.
  const [principalKind, setPrincipalKind] = useUrlState(
    KIND_FILTER,
    ANY_PRINCIPAL_KIND,
  );
  const [subject, setSubject] = useTableQuery(PAGE_TABLE);
  // The subject lists once typing settles, not on each keystroke.
  const subjectFilter = useDebouncedValue(subject.trim());
  const facets = useServerFacets(CAPABILITY_FACETS, PAGE_TABLE);
  const chosenStates = facets.selection[LIFECYCLE_FACET_ID];
  const statuses = useMemo(
    () => dispositionsFor(chosenStates ?? []),
    [chosenStates],
  );
  const { controls } = facets;
  const facetControls = useMemo(
    () => controls(NO_COUNTS, FACET_COUNTING.withheld),
    [controls],
  );
  // A grant links here with its session: what revoking it stops.
  const [session, setSession] = useUrlState(SESSION_FILTER, "");
  // A capability links here with its run: what revoking the run stops.
  const [run, setRun] = useUrlState(RUN_FILTER, "");
  const [revokeRunTarget, setRevokeRunTarget] = useState<string | null>(null);

  const browseQuery = useInfiniteQuery({
    queryKey: [
      "capabilities",
      tenantId,
      principalKind,
      subjectFilter,
      statuses,
      session,
      run,
    ],
    enabled: !!tenantId,
    retry: false, // queryFn toasts real failures.
    initialPageParam: "",
    queryFn: async ({ pageParam, signal }) => {
      try {
        const page = await capabilityClient.listCapabilities(
          {
            tenantId,
            principalKind: Number(principalKind),
            subject: subjectFilter,
            session,
            runId: run,
            dispositions: statuses,
            sortOrder: SortOrder.DESC,
            page: { pageSize: CAPABILITIES_PAGE_SIZE, pageToken: pageParam },
            includeUsage: true,
            includeLeases: true,
          },
          { signal },
        );
        const capabilities = page.capabilities;
        // A capability with no usage entry was never used.
        const used = new Map(page.usage.map((u) => [u.capabilityId, u]));
        const usage: UsageMap = new Map(
          capabilities.map((c) => {
            const u = used.get(c.id);
            return [
              c.id,
              u ? { requestCount: u.requestCount, spent: u.spent } : "never",
            ] as const;
          }),
        );
        const leases: LeaseMap = new Map(
          page.leases.map((l) => [l.capabilityId, l] as const),
        );
        return {
          items: capabilities,
          usage,
          leases,
          next: page.page?.nextPageToken ?? "",
        };
      } catch (err) {
        // A list superseded by a newer filter is cancelled, not failed.
        if (!isAbortError(err)) {
          showNotification({
            type: "error",
            title: "Load failed",
            message: errorMessage(err, "Failed to list capabilities"),
          });
        }
        throw err;
      }
    },
    getNextPageParam: (last) => last.next || undefined,
    // While a new filter loads, keep this tenant's last list on screen: the
    // table fell back to its skeleton for the round trip, unmounting its rows
    // and any row menu open under the pointer. Never another tenant's rows.
    placeholderData: (previous, previousQuery) =>
      previousQuery?.queryKey[CAPABILITIES_TENANT_INDEX] === tenantId
        ? previous
        : undefined,
  });
  const items = useMemo(
    () => browseQuery.data?.pages.flatMap((p) => p.items) ?? [],
    [browseQuery.data],
  );
  const usage = useMemo(
    () =>
      browseQuery.data
        ? new Map(browseQuery.data.pages.flatMap((p) => [...p.usage]))
        : EMPTY_USAGE,
    [browseQuery.data],
  );
  const leases = useMemo(
    () =>
      browseQuery.data
        ? new Map(browseQuery.data.pages.flatMap((p) => [...p.leases]))
        : EMPTY_LEASES,
    [browseQuery.data],
  );
  const loading = browseQuery.isFetching;
  const fetchList = async () => {
    await browseQuery.refetch();
  };

  // ── issue dialog ────────────────────────────────────────────────────
  const [createOpen, setCreateOpen] = useState(false);
  // The palette offers the create while this page does.
  usePageAction(
    !changesBlocked
      ? {
          id: CREATE_ACTION.capability,
          label: "Issue capability",
          description: "A capability for an agent or a user of this tenant",
          icon: PlusIcon,
          category: "create",
          perform: () => setCreateOpen(true),
        }
      : null,
  );
  // The Issue dialog owns its form + reveal state. The page keeps only the
  // open flag (above) + the two callbacks the dialog needs:

  // onIssued — show the just-issued capability: the filters move to its
  // principal and take in the active ones, so it is on the list, newest
  // first, when the reveal panel closes.
  const handleIssued = (
    _capability: Capability,
    kind: string,
    subj: string,
  ) => {
    setPrincipalKind(kind);
    setSubject(subj);
    setSession("");
    if (chosenStates?.length && !chosenStates.includes(ACTIVE_STATE)) {
      facets.choose(LIFECYCLE_FACET_ID, [...chosenStates, ACTIVE_STATE]);
    }
  };

  // onClose — close the dialog and refetch so the list reflects the server
  // (the seeded single row is replaced by the authoritative List response).
  const handleIssueClose = () => {
    setCreateOpen(false);
    void fetchList();
  };

  // ── details ─────────────────────────────────────────────────────────
  // Read-only "everything we know about this capability" panel, opened
  // from a row or its kebab menu, beside the list. Mirrors what the List
  // response already carries plus the usage snapshot we've already
  // fetched, and the record for who issued it and why it was revoked.
  // Token plaintext is NOT shown (the issuer keeps no copy by design; only
  // the freshly-issued reveal panel sees it). The capability open in it is
  // in the URL (?id=), so the audit log can link to one and an open one's
  // address is its link.
  const linked = useDetailPanel();

  // ── revoke ──────────────────────────────────────────────────────────
  const [revokeTarget, setRevokeTarget] = useState<Capability | null>(null);
  const [revokeCopyOpen, setRevokeCopyOpen] = useState(false);
  const [copyUsageOpen, setCopyUsageOpen] = useState(false);

  // The audit log links by id alone; the dialog reads a capability the
  // browsed list does not hold from its record.
  const listedTarget = items.find((c) => c.id === linked.openId) ?? null;

  // ── none to show ────────────────────────────────────────────────────
  const clearFilters = () => {
    setPrincipalKind(ANY_PRINCIPAL_KIND);
    setSubject("");
    setSession("");
    setRun("");
    facets.clear();
  };
  const activeOnly = showsActiveOnly(facets.selection);
  // The listing matches a subject, not an id, so an id typed here is offered
  // as what it is: the address of one capability.
  const typedId = isUuid(subjectFilter) ? subjectFilter : null;
  const empty: LifecycleEmpty = typedId
    ? {
        reason: "filtered",
        message: "No capability has this subject.",
        alternatives: [
          {
            label: "Open the capability with this id",
            onClick: () => linked.open(typedId),
          },
        ],
      }
    : lifecycleEmpty({
        what: "capabilities",
        searched: subjectFilter !== "",
        narrowed:
          principalKind !== ANY_PRINCIPAL_KIND ||
          session !== "" ||
          run !== "" ||
          (!activeOnly && activeFacets(facets.selection) > 0),
        loaded: items.length,
        showEnded: activeOnly ? facets.clear : undefined,
      });

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div>
          <h2 className="flex items-center gap-2 text-lg font-semibold">
            Capabilities <HelpTip topic="capability" />
          </h2>
          <p className={cn(T.helper, "max-w-prose")}>
            Short-lived tokens that let agents and services act for{" "}
            {tenant.displayName || "this tenant"}, each only for what it names.
          </p>
        </div>
        <div className="flex flex-wrap gap-2">
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button variant="outline">
                Biscuit copies
                <ChevronDownIcon className="size-4" />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end">
              <DropdownMenuItem onSelect={() => setCopyUsageOpen(true)}>
                <EyeIcon className="size-4" />
                Check a copy&apos;s usage…
              </DropdownMenuItem>
              <DropdownMenuItem
                variant="destructive"
                onSelect={() => setRevokeCopyOpen(true)}
              >
                <TrashIcon className="size-4" />
                Revoke a copy…
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
          <Button
            onClick={() => setCreateOpen(true)}
            disabled={Boolean(changesBlocked)}
            title={changesBlocked ?? undefined}
          >
            <PlusIcon className="size-4" />
            Issue capability
          </Button>
        </div>
      </div>

      {/* ─── Filters ───────────────────────────────────────────────── */}
      <TableToolbar
        query={subject}
        onQueryChange={setSubject}
        placeholder="Find by exact subject, or by capability id…"
        searchLabel="Find a capability"
        facets={facetControls}
        count={
          browseQuery.data
            ? { shown: items.length, total: items.length }
            : undefined
        }
        actions={
          <RefreshButton onClick={() => void fetchList()} busy={loading} />
        }
      >
        <Select
          aria-label="Kind"
          options={PRINCIPAL_KIND_FILTER_OPTIONS}
          value={principalKind}
          onChange={setPrincipalKind}
        />
      </TableToolbar>
      {session ? (
        <div className="flex flex-wrap items-center gap-2 text-sm">
          <span className="text-muted-foreground">OAuth session</span>
          <code className="font-mono text-xs break-all">{session}</code>
          <Button variant="ghost" size="sm" onClick={() => setSession("")}>
            Every session
          </Button>
        </div>
      ) : null}
      {run ? (
        <div className="flex flex-wrap items-center gap-2 text-sm">
          <span className="text-muted-foreground">Agent run</span>
          <code className="font-mono text-xs break-all">{run}</code>
          <Button variant="ghost" size="sm" onClick={() => setRun("")}>
            Every run
          </Button>
          <Button
            variant="outline"
            size="sm"
            onClick={() => setRevokeRunTarget(run)}
          >
            Revoke this run…
          </Button>
        </div>
      ) : null}

      {/* ─── Result table ────────────────────────────────────────────── */}
      <Card className="@container p-0">
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead className="@xl:w-70">ID</TableHead>
              <TableHead>
                <span className="inline-flex items-center gap-1">
                  Acts as <HelpTip topic="principal" />
                </span>
              </TableHead>
              <TableHead>Can do</TableHead>
              <TableHead className={COL_AUDIENCE}>
                <span className="inline-flex items-center gap-1">
                  Planes <HelpTip topic="plane" />
                </span>
              </TableHead>
              <TableHead className={COL_ISSUED}>Issued</TableHead>
              <TableHead className={COL_EXPIRES}>Expires</TableHead>
              <TableHead numeric className={COL_USAGE}>
                Usage
              </TableHead>
              <TableHead className="w-25">Status</TableHead>
              <TableHead className="w-12 text-right">
                <span className="sr-only">Actions</span>
              </TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {loading && items.length === 0 ? (
              [0, 1, 2].map((i) => (
                <TableRow key={`s-${i}`}>
                  <TableCell colSpan={COLUMN_COUNT} className="py-3">
                    <Skeleton className="h-7 w-full" />
                  </TableCell>
                </TableRow>
              ))
            ) : browseQuery.isError && !browseQuery.data ? (
              // "No capabilities for this principal" for a failed list hides live grants.
              <TableRow>
                <TableCell colSpan={COLUMN_COUNT} className="h-40 text-center">
                  <ListLoadError
                    what="Capabilities"
                    reason={errorMessage(browseQuery.error)}
                    error={browseQuery.error}
                    onRetry={() => void browseQuery.refetch()}
                  />
                </TableCell>
              </TableRow>
            ) : items.length === 0 ? (
              <EmptyTableRow
                colSpan={COLUMN_COUNT}
                icon={KeyIcon}
                what="capabilities"
                {...empty}
                onClearFilters={clearFilters}
                purpose="A capability lets an agent or a service act for this tenant, for a short time and only for what it names."
                action={{
                  label: "Issue capability",
                  onClick: () => setCreateOpen(true),
                  disabled: Boolean(changesBlocked),
                  title: changesBlocked ?? undefined,
                }}
              />
            ) : (
              items.map((c) => {
                const status = capabilityStatus(c);
                const row = openableRow(() => linked.open(c.id));
                return (
                  <TableRow
                    key={c.id}
                    {...row}
                    {...linked.rowProps(c.id)}
                    className={cn("group", row.className)}
                  >
                    <TableCell>
                      <span
                        className="block max-w-24 truncate @xl:max-w-65 font-mono text-xs"
                        title={c.id}
                      >
                        {c.id}
                      </span>
                      {c.parentId && (
                        <span
                          className={cn(
                            T.codeSmall,
                            "block max-w-24 truncate @xl:max-w-65 text-muted-foreground",
                          )}
                          title={`parent: ${c.parentId}`}
                        >
                          ↪ {c.parentId.slice(0, 8)}…
                        </span>
                      )}
                    </TableCell>
                    <TableCell>
                      <span className="block text-xs text-muted-foreground">
                        {principalKindLabel(c.subject?.kind)}
                      </span>
                      <span
                        className="block max-w-32 truncate @xl:max-w-48 font-mono text-xs"
                        title={c.subject?.subject}
                      >
                        {c.subject?.subject || "—"}
                      </span>
                      <GrantLink cap={c} />
                    </TableCell>
                    {/* Caveats wrap: resource prefixes are free text, and a
                        long one on a single line would widen the whole table. */}
                    <TableCell className="whitespace-normal">
                      <div className="flex flex-wrap gap-1">
                        {(c.caveats?.ops ?? []).map((op) => (
                          <Badge
                            key={op}
                            variant="outline"
                            className="font-mono"
                          >
                            {op}
                          </Badge>
                        ))}
                      </div>
                      {/* One label per prefix, the full URI on hover and in
                          the details panel. The column is narrow, so a label
                          wraps only between path segments and id groups,
                          never a character per line. */}
                      {(c.caveats?.resourcePrefixes ?? []).map((p) => (
                        <div
                          key={p}
                          className={cn(
                            T.codeSmall,
                            "mt-1 text-muted-foreground",
                          )}
                          title={p}
                        >
                          {labelBreakPieces(
                            objectGrantLabel(p, c.subject?.tenantId ?? ""),
                          ).map((piece, i) => (
                            <Fragment key={i}>
                              {piece}
                              <wbr />
                            </Fragment>
                          ))}
                        </div>
                      ))}
                    </TableCell>
                    <TableCell className={COL_AUDIENCE}>
                      <div className="flex flex-wrap gap-1">
                        {c.audience.map((a) => (
                          <Badge key={a} variant="secondary">
                            {a}
                          </Badge>
                        ))}
                      </div>
                    </TableCell>
                    <TableCell
                      className={cn(
                        COL_ISSUED,
                        T.code,
                        // Date, time and offset may stack: on one line the
                        // timestamp alone pushed the table past its card.
                        "whitespace-normal text-muted-foreground",
                      )}
                    >
                      <Timestamp ts={c.issuedAt} wrap />
                    </TableCell>
                    <TableCell
                      className={cn(
                        COL_EXPIRES,
                        T.code,
                        // Date, time and offset may stack: on one line the
                        // timestamp alone pushed the table past its card.
                        "whitespace-normal text-muted-foreground",
                      )}
                    >
                      <Timestamp ts={c.expiresAt} wrap />
                    </TableCell>
                    <TableCell numeric className={cn(COL_USAGE, T.code)}>
                      {(() => {
                        const u = usage.get(c.id);
                        if (u === undefined)
                          return (
                            <span className="text-muted-foreground">…</span>
                          );
                        const lease = leases.get(c.id);
                        const leaseLine = lease && (
                          <div className="text-muted-foreground">
                            {leaseSummary(lease, new Date(), SPEND_DIGITS)}
                          </div>
                        );
                        if (u === "never")
                          return (
                            <div className="space-y-0.5">
                              <span className="text-muted-foreground">
                                never used
                              </span>
                              {leaseLine}
                            </div>
                          );
                        const reqCap = requestLimit(c.caveats);
                        const budgetCap = budgetLimit(c.caveats?.budgetCeiling);
                        // Usage row → caveats → XXX fallback. A "USD"
                        // default would lie about the actual unit when
                        // both are absent (metering-only capabilities).
                        const cellUnit =
                          u.spent?.currencyCode ||
                          budgetUnit(c.caveats?.budgetCeiling) ||
                          ABSTRACT_UNIT_CODE;
                        return (
                          <div className="space-y-0.5">
                            <div>
                              <span className="text-muted-foreground">
                                req{" "}
                              </span>
                              {u.requestCount.toString()}
                              {reqCap !== null && (
                                <span className="text-muted-foreground">
                                  {" "}
                                  / {reqCap}
                                </span>
                              )}
                            </div>
                            <div>
                              {formatMoney(u.spent, {
                                fallbackUnit: cellUnit,
                                fractionDigits: SPEND_DIGITS,
                              })}
                              {budgetCap !== undefined && (
                                <span className="text-muted-foreground">
                                  {" "}
                                  /{" "}
                                  {formatMoney(budgetCap, {
                                    fallbackUnit: cellUnit,
                                  })}
                                </span>
                              )}
                            </div>
                            {leaseLine}
                          </div>
                        );
                      })()}
                    </TableCell>
                    <TableCell>
                      <Badge variant={status.variant} className={T.code}>
                        {status.label}
                      </Badge>
                    </TableCell>
                    <TableCell className="text-right">
                      <RowMenu label={`Actions for capability ${c.id}`}>
                        <DropdownMenuItem onSelect={() => linked.open(c.id)}>
                          <EyeIcon className="size-4" />
                          Open capability
                        </DropdownMenuItem>
                        <RevokeCapabilityItem
                          cap={c}
                          onSelect={() => setRevokeTarget(c)}
                        />
                      </RowMenu>
                    </TableCell>
                  </TableRow>
                );
              })
            )}
          </TableBody>
        </Table>
        {browseQuery.hasNextPage && (
          <div className="flex justify-center border-t p-3">
            <Button
              variant="outline"
              size="sm"
              onClick={() => void browseQuery.fetchNextPage()}
              disabled={loading}
            >
              Load more
            </Button>
          </div>
        )}
      </Card>

      {/* ─── Issue dialog ────────────────────────────────────────────── */}
      <IssueCapabilityDialog
        open={createOpen}
        tenantId={tenantId}
        onClose={handleIssueClose}
        onIssued={handleIssued}
      />

      {/* ─── Details panel ─────────────────────────────────────────── */}
      <CapabilityDetailsPanel
        id={linked.openId}
        cap={listedTarget}
        usageEntry={linked.openId ? usage.get(linked.openId) : undefined}
        onClose={linked.close}
        onRevoke={setRevokeTarget}
        tenant={tenant.slug || tenantId}
        onRevokeRun={setRevokeRunTarget}
      />

      {/* ─── Revoke a run confirm ──────────────────────────────────── */}
      <RevokeRunDialog
        tenantId={tenantId}
        run={revokeRunTarget}
        onClose={() => setRevokeRunTarget(null)}
        onRevoked={() => void fetchList()}
      />

      {/* ─── Revoke confirm ────────────────────────────────────────── */}
      <RevokeCapabilityDialog
        caps={revokeTarget ? [revokeTarget] : NO_CAPABILITIES}
        onClose={() => setRevokeTarget(null)}
        onRevoked={() => void fetchList()}
      />

      {/* ─── Revoke one Biscuit copy ───────────────────────────────── */}
      <RevokeBiscuitCopyDialog
        open={revokeCopyOpen}
        onClose={() => setRevokeCopyOpen(false)}
      />

      {/* ─── One Biscuit copy's usage ──────────────────────────────── */}
      <BiscuitCopyUsageDialog
        open={copyUsageOpen}
        onClose={() => setCopyUsageOpen(false)}
      />
    </div>
  );
}

/** The OAuth grant a listed capability was exchanged under, as a link. */
function GrantLink({ cap }: { cap: Capability }) {
  const grant = capabilityGrant(cap);
  if (!grant) return null;
  return (
    <Link
      href={grant.href}
      onClick={(e) => e.stopPropagation()}
      className="block text-xs text-primary hover:underline"
      title={`OAuth grant ${grant.id}`}
    >
      OAuth grant
    </Link>
  );
}
