"use client";

// /capabilities — every tenant's capabilities in one list, newest first: the
// platform's index beside Buckets and Collections, for a caller spanning
// tenants. Each row opens the capability in its tenant's workspace; one or
// several are revoked from here. The states and a principal's prefix narrow
// the listing on the server, the search the rows read.
import { useMemo, useState } from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import {
  useInfiniteQuery,
  useQuery,
  useQueryClient,
} from "@tanstack/react-query";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import {
  ArrowRightIcon,
  ShieldCheckIcon,
  TrashIcon,
} from "@heroicons/react/24/outline";

import { PageHeader } from "@/components/layout/PageHeader";
import {
  CapabilityReach,
  reachText,
} from "@/components/features/capabilities/CapabilityReach";
import { RevokeCapabilityItem } from "@/components/features/capabilities/RevokeCapabilityItem";
import { RevokeCapabilityDialog } from "@/components/features/capabilities/RevokeCapabilityDialog";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { DropdownMenuItem } from "@/components/ui/dropdown-menu";
import { HelpTip } from "@/components/ui/HelpTip";
import { openableRow } from "@/components/ui/RecordDialog";
import { RefreshButton } from "@/components/ui/RefreshButton";
import { RowMenu } from "@/components/ui/RowMenu";
import { SelectionBar } from "@/components/ui/SelectionBar";
import { Card } from "@/components/ui/Card";
import { EmptyTableRow } from "@/components/ui/EmptyState";
import { LifecycleBadge } from "@/components/ui/LifecycleBadge";
import { ListLoadError } from "@/components/ui/ListLoadError";
import { Skeleton } from "@/components/ui/Skeleton";
import { SortableHead } from "@/components/ui/SortHeader";
import { TableToolbar } from "@/components/ui/TableToolbar";
import {
  Table,
  TableBody,
  TableCell,
  TableHeader,
  TableRow,
  TableHead,
  SHOWN_IN_CARD,
} from "@/components/ui/table";
import { RelativeTime } from "@/components/RelativeTime";
import type { Capability } from "@/gen/paladin/admin/v1/capability_service_pb";
import { errorMessage } from "@/hooks/errorContract";
import { useServerFacets } from "@/hooks/useTableFacets";
import { useTableView } from "@/hooks/useTableView";
import { textParam, useUrlState } from "@/hooks/useUrlState";
import { principalKindLabel } from "@/lib/capabilityPrincipal";
import {
  CAPABILITY_FACETS,
  capabilityLifecycle,
  dispositionsFor,
} from "@/lib/capabilityLifecycle";
import { capabilityHref, tenantHref } from "@/lib/navigation/hrefs";
import { isCapabilityActive } from "@/lib/capability/disposition";
import {
  PLATFORM_CAPABILITIES_QUERY_KEY,
  platformCapabilitiesExportPages,
  platformCapabilitiesQuery,
} from "@/lib/queries/platformCapabilities";
import { tenantsQuery } from "@/lib/queries/tenants";
import { FACET_COUNTING, activeFacets } from "@/lib/table/facets";
import { LIFECYCLE_BADGE, showsActiveOnly } from "@/lib/table/lifecycle";
import { SHOW_MORE_LABEL, lifecycleEmpty } from "@/lib/table/lifecycleEmpty";
import { exportColumns, type TableColumns } from "@/lib/table/columns";
import { pagedCsvExport } from "@/lib/table/csv";
import { formatCount } from "@/lib/format/locale";
import { formatTimestampUTC } from "@/lib/format/timestamp";
import { PAGE_TABLE } from "@/lib/table/urlState";
import type { SortAccessors } from "@/lib/table/view";
import { LINK_TARGET } from "@/lib/ui/links";
import { T } from "@/lib/ui/typography";
import { cn } from "@/lib/utils";
import { TABLE_IDS } from "@/lib/preferences/tableIds";

// The columns of the table; the empty and loading rows span them.
const COLUMNS = 9;
const STATE_FACET = CAPABILITY_FACETS[0].id;
/** The address's name for the start of the principals listed. */
const PRINCIPAL_PARAM = textParam("principal");
// The facets are not counted: the listing pages, and a count would take a
// read of every page.
const NO_COUNTS = new Map();
// Optional columns appear by the width of the table's card.
const COL_REACH = cn("hidden @2xl:table-cell", SHOWN_IN_CARD);
const COL_CLIENT = cn("hidden @4xl:table-cell", SHOWN_IN_CARD);
const COL_ISSUED = cn("hidden @5xl:table-cell", SHOWN_IN_CARD);

type Column = "tenant" | "principal" | "state" | "issued" | "expires";
/** Stands for a value a capability does not have. */
const NONE = "—";
const when = (t: Capability["issuedAt"]) => (t ? formatTimestampUTC(t) : NONE);
const ms = (t: Capability["issuedAt"]) =>
  t ? timestampDate(t).getTime() : undefined;

export default function PlatformCapabilitiesPage() {
  const facets = useServerFacets(
    CAPABILITY_FACETS,
    PAGE_TABLE,
    TABLE_IDS.capabilities,
  );
  const dispositions = useMemo(
    () => dispositionsFor(facets.selection[STATE_FACET] ?? []),
    [facets.selection],
  );
  const [subjectPrefix, setSubjectPrefix] = useUrlState(PRINCIPAL_PARAM, "");
  const listing = { dispositions, subjectPrefix };
  const query = useInfiniteQuery(platformCapabilitiesQuery(listing));
  // Names each row's tenant; trashed ones too, whose capabilities remain.
  const tenants = useQuery(tenantsQuery("all"));
  const tenantOf = useMemo(
    () => new Map((tenants.data ?? []).map((t) => [t.tenantId, t])),
    [tenants.data],
  );
  const rows = useMemo(
    () => query.data?.pages.flatMap((p) => p.capabilities) ?? [],
    [query.data],
  );
  const { tenantName, sortBy, searchIn } = useMemo(() => {
    const name = (c: Capability) => {
      const id = c.subject?.tenantId ?? "";
      const t = tenantOf.get(id);
      return t?.displayName || t?.slug || id;
    };
    const accessors: SortAccessors<Capability, Column> = {
      tenant: name,
      principal: (c) => c.subject?.subject ?? "",
      state: (c) => LIFECYCLE_BADGE[capabilityLifecycle(c)].label,
      issued: (c) => ms(c.issuedAt),
      expires: (c) => ms(c.expiresAt),
    };
    const search = (c: Capability) => [
      name(c),
      c.subject?.subject ?? "",
      c.clientId,
      c.id,
    ];
    return { tenantName: name, sortBy: accessors, searchIn: search };
  }, [tenantOf]);
  // The header's labels and the export's text: the full principal and its
  // kind, absolute times where the cells say "in 3 days".
  const columns = useMemo<
    TableColumns<Capability, Column | "client" | "reach" | "actions">
  >(
    () => ({
      tenant: { header: "Tenant", text: tenantName },
      principal: {
        header: "Acts as",
        text: (c) =>
          `${c.subject?.subject || c.id} (${principalKindLabel(c.subject?.kind)})`,
      },
      reach: { header: "Can do", text: reachText },
      client: { header: "Through", text: (c) => c.clientId || NONE },
      state: {
        header: "State",
        text: (c) => LIFECYCLE_BADGE[capabilityLifecycle(c)].label,
      },
      issued: { header: "Issued", text: (c) => when(c.issuedAt) },
      expires: { header: "Expires", text: (c) => when(c.expiresAt) },
      actions: { header: "Actions" },
    }),
    [tenantName],
  );
  const view = useTableView(rows, {
    text: searchIn,
    accessors: sortBy,
    url: PAGE_TABLE,
  });
  const sortProps = { current: view.sort, onSort: view.toggleSort };
  const searchText = view.query.trim();
  const router = useRouter();
  const queryClient = useQueryClient();
  const [selected, setSelected] = useState<ReadonlySet<string>>(new Set());
  // The capabilities the open confirmation revokes, as they were when it was
  // opened: the list reads again behind it.
  const [revoking, setRevoking] = useState<readonly Capability[]>([]);
  const revocable = view.rows.filter(isCapabilityActive);
  // Only what is on screen: a search or a reload that hides a row lets it go.
  const chosen = revocable.filter((c) => selected.has(c.id));
  const allChosen = revocable.length > 0 && chosen.length === revocable.length;
  const select = (id: string, on: boolean) =>
    setSelected((s) => {
      const next = new Set(s);
      if (on) next.add(id);
      else next.delete(id);
      return next;
    });
  const activeOnly = showsActiveOnly(facets.selection);
  const { controls } = facets;
  const facetControls = useMemo(
    () => controls(NO_COUNTS, FACET_COUNTING.withheld),
    [controls],
  );

  return (
    <div className="space-y-4">
      <PageHeader
        title="Capabilities"
        titleAside={<HelpTip topic="capability" />}
        description="Every tenant's capabilities, newest first."
        showDefaultActions={false}
      />
      {query.isError ? (
        <ListLoadError
          what="the capabilities"
          reason={errorMessage(query.error, "the request failed")}
          error={query.error}
          onRetry={() => void query.refetch()}
        />
      ) : (
        <div className="space-y-3">
          <TableToolbar
            query={view.query}
            onQueryChange={view.setQuery}
            placeholder="Search by tenant, subject, application or id…"
            searchLabel="Search capabilities"
            facets={facetControls}
            savedFacets={facets.saved}
            count={
              query.isPending
                ? undefined
                : { shown: view.rows.length, total: rows.length }
            }
            csv={pagedCsvExport({
              name: TABLE_IDS.capabilities,
              columns: exportColumns(columns),
              shown: view.rows,
              more: query.hasNextPage,
              fetchPage: platformCapabilitiesExportPages(listing),
              view: view.apply,
            })}
            actions={
              <RefreshButton
                onClick={() => void query.refetch()}
                busy={query.isFetching}
              />
            }
          />
          {subjectPrefix ? (
            <div className="flex flex-wrap items-center gap-2 text-sm">
              <span className="text-muted-foreground">
                Principals starting with
              </span>
              <code className={cn(T.code, "break-all")}>{subjectPrefix}</code>
              <Button
                variant="ghost"
                size="sm"
                onClick={() => setSubjectPrefix("")}
              >
                Every principal
              </Button>
            </div>
          ) : null}
          {/* The search reads the loaded rows; a principal on a later page is
              one the server has to find. */}
          {searchText !== "" && query.hasNextPage ? (
            <div className="flex flex-wrap items-center gap-2">
              <span className={T.hint}>
                Searched the {formatCount(rows.length)} loaded. On the server:
              </span>
              <Button
                variant="outline"
                size="sm"
                className="max-w-full"
                onClick={() => {
                  setSubjectPrefix(searchText);
                  view.setQuery("");
                }}
              >
                <span className="truncate">
                  Find principals starting with “{searchText}”
                </span>
              </Button>
            </div>
          ) : null}
          <Card className="@container p-0">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead className="w-10">
                    <Checkbox
                      aria-label="Select every active capability shown"
                      checked={allChosen}
                      disabled={revocable.length === 0}
                      onCheckedChange={(on) =>
                        setSelected(
                          new Set(
                            on === true ? revocable.map((c) => c.id) : [],
                          ),
                        )
                      }
                    />
                  </TableHead>
                  <SortableHead
                    label={columns.principal.header}
                    column="principal"
                    after={<HelpTip topic="principal" />}
                    {...sortProps}
                  />
                  <SortableHead
                    label={columns.tenant.header}
                    column="tenant"
                    {...sortProps}
                  />
                  <TableHead className={COL_REACH}>
                    {columns.reach.header}
                  </TableHead>
                  <TableHead className={COL_CLIENT}>
                    {columns.client.header}
                  </TableHead>
                  <SortableHead
                    label={columns.state.header}
                    column="state"
                    {...sortProps}
                  />
                  <SortableHead
                    label={columns.issued.header}
                    column="issued"
                    className={COL_ISSUED}
                    {...sortProps}
                  />
                  <SortableHead
                    label={columns.expires.header}
                    column="expires"
                    {...sortProps}
                  />
                  <TableHead className="w-12">
                    <span className="sr-only">{columns.actions.header}</span>
                  </TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {query.isPending ? (
                  <TableRow>
                    <TableCell colSpan={COLUMNS}>
                      <Skeleton className="h-8 w-full" />
                    </TableCell>
                  </TableRow>
                ) : view.rows.length === 0 ? (
                  <EmptyTableRow
                    colSpan={COLUMNS}
                    icon={ShieldCheckIcon}
                    what="capabilities"
                    {...lifecycleEmpty({
                      what: "capabilities",
                      searched: view.query !== "",
                      narrowed:
                        subjectPrefix !== "" ||
                        (!activeOnly && activeFacets(facets.selection) > 0),
                      loaded: rows.length,
                      more: query.hasNextPage
                        ? {
                            load: () => void query.fetchNextPage(),
                            loading: query.isFetchingNextPage,
                          }
                        : null,
                      showEnded: activeOnly ? facets.clear : undefined,
                    })}
                    onClearFilters={() => {
                      view.setQuery("");
                      facets.clear();
                      setSubjectPrefix("");
                    }}
                    purpose="A capability is issued in a tenant's workspace, or exchanged by an agent connected through OAuth."
                  />
                ) : (
                  view.rows.map((c) => {
                    const tenant = c.subject?.tenantId ?? "";
                    const handle = tenantOf.get(tenant)?.slug || tenant;
                    const href = capabilityHref(handle, c.id);
                    const active = isCapabilityActive(c);
                    return (
                      <TableRow
                        key={c.id}
                        {...openableRow(() => router.push(href))}
                        // It opens a page, not a panel over this one.
                        aria-haspopup={undefined}
                        data-state={
                          active && selected.has(c.id) ? "selected" : undefined
                        }
                      >
                        <TableCell className="w-10">
                          {active ? (
                            <Checkbox
                              aria-label={`Select capability ${c.id}`}
                              checked={selected.has(c.id)}
                              onCheckedChange={(on) =>
                                select(c.id, on === true)
                              }
                            />
                          ) : null}
                        </TableCell>
                        <TableCell className="whitespace-normal">
                          <Link
                            href={href}
                            className={cn(
                              LINK_TARGET,
                              T.code,
                              "break-all hover:underline",
                            )}
                          >
                            {c.subject?.subject || c.id}
                          </Link>
                          <span className="block text-xs text-muted-foreground">
                            {principalKindLabel(c.subject?.kind)}
                          </span>
                        </TableCell>
                        <TableCell className="whitespace-normal">
                          <Link
                            href={tenantHref(handle)}
                            className={cn(
                              LINK_TARGET,
                              "text-xs text-muted-foreground hover:text-foreground hover:underline",
                            )}
                          >
                            {tenantName(c)}
                          </Link>
                        </TableCell>
                        <TableCell
                          className={cn(COL_REACH, "whitespace-normal")}
                        >
                          <CapabilityReach cap={c} />
                        </TableCell>
                        <TableCell
                          className={cn(
                            COL_CLIENT,
                            T.code,
                            "whitespace-normal break-all",
                          )}
                        >
                          {c.clientId || "—"}
                        </TableCell>
                        <TableCell>
                          <LifecycleBadge state={capabilityLifecycle(c)} />
                        </TableCell>
                        <TableCell className={COL_ISSUED}>
                          <RelativeTime ts={c.issuedAt} />
                        </TableCell>
                        <TableCell>
                          <RelativeTime ts={c.expiresAt} />
                        </TableCell>
                        <TableCell className="text-right">
                          <RowMenu label={`Actions for capability ${c.id}`}>
                            <DropdownMenuItem asChild>
                              <Link href={href}>
                                <ArrowRightIcon className="size-4" />
                                Open capability
                              </Link>
                            </DropdownMenuItem>
                            <RevokeCapabilityItem
                              cap={c}
                              onSelect={() => setRevoking([c])}
                            />
                          </RowMenu>
                        </TableCell>
                      </TableRow>
                    );
                  })
                )}
              </TableBody>
            </Table>
          </Card>
          {query.hasNextPage ? (
            <Button
              variant="outline"
              size="sm"
              onClick={() => void query.fetchNextPage()}
              disabled={query.isFetchingNextPage}
            >
              {query.isFetchingNextPage ? "Loading…" : SHOW_MORE_LABEL}
            </Button>
          ) : null}
          <SelectionBar
            count={chosen.length}
            onClear={() => setSelected(new Set())}
          >
            <Button
              size="sm"
              variant="ghost"
              className="text-destructive"
              onClick={() => setRevoking(chosen)}
            >
              <TrashIcon className="size-4" />
              Revoke…
            </Button>
          </SelectionBar>
        </div>
      )}
      <RevokeCapabilityDialog
        caps={revoking}
        onClose={() => setRevoking([])}
        onRevoked={() =>
          void queryClient.invalidateQueries({
            queryKey: PLATFORM_CAPABILITIES_QUERY_KEY,
          })
        }
      />
    </div>
  );
}
