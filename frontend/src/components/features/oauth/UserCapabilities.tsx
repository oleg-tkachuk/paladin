"use client";

// The capabilities acting on a user's behalf: what each agent the user let in
// through OAuth may do as them, and until when. Read from IAM, so it works
// without the admin plane; the states narrow the listing on the server, the
// search the rows read.
import { useMemo } from "react";
import Link from "next/link";
import { useInfiniteQuery } from "@tanstack/react-query";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import { IdentificationIcon } from "@heroicons/react/24/outline";

import { Button } from "@/components/ui/button";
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
} from "@/components/ui/table";
import { RelativeTime } from "@/components/RelativeTime";
import type { UserCapability } from "@/gen/paladin/iam/v1/user_service_pb";
import { errorMessage } from "@/hooks/errorContract";
import { useServerFacets } from "@/hooks/useTableFacets";
import { useTableView } from "@/hooks/useTableView";
import { textParam, useUrlState } from "@/hooks/useUrlState";
import { grantHref, ownGrantHref } from "@/lib/oauthGrants";
import {
  userCapabilitiesExportPages,
  userCapabilitiesQuery,
} from "@/lib/queries/userCapabilities";
import { exportColumns, type TableColumns } from "@/lib/table/columns";
import { pagedCsvExport } from "@/lib/table/csv";
import { formatTimestampUTC } from "@/lib/format/timestamp";
import { FACET_COUNTING, activeFacets } from "@/lib/table/facets";
import { LIFECYCLE_BADGE, showsActiveOnly } from "@/lib/table/lifecycle";
import { SHOW_MORE_LABEL, lifecycleEmpty } from "@/lib/table/lifecycleEmpty";
import type { SortAccessors } from "@/lib/table/view";
import {
  USER_CAPABILITIES_GRANT_PARAM,
  USER_CAPABILITIES_TABLE,
  USER_CAPABILITY_FACETS,
  statesFor,
  userCapabilityLifecycle,
} from "@/lib/userCapabilities";
import { userTenant } from "@/lib/userPath";
import { T } from "@/lib/ui/typography";
import { cn } from "@/lib/utils";
import { TABLE_IDS } from "@/lib/preferences/tableIds";

// The columns of the table; the empty and loading rows span them.
const COLUMNS = 6;
// The state facet's id, whose choices become the states asked for.
const STATE_FACET = USER_CAPABILITY_FACETS[0].id;
// The facets are not counted: the listing pages, and a count would take a
// read of every page.
const NO_COUNTS = new Map();
const GRANT_FILTER = textParam(USER_CAPABILITIES_GRANT_PARAM);

type Column = "application" | "state" | "issued" | "expires";
const ms = (t: UserCapability["issuedAt"]) =>
  t ? timestampDate(t).getTime() : undefined;
const SORT_BY: SortAccessors<UserCapability, Column> = {
  application: (c) => c.clientId,
  state: (c) => LIFECYCLE_BADGE[userCapabilityLifecycle(c)].label,
  issued: (c) => ms(c.issuedAt),
  expires: (c) => ms(c.expiresAt),
};
/** Stands for a value a capability does not have. */
const NONE = "—";
const when = (t: UserCapability["issuedAt"]) =>
  t ? formatTimestampUTC(t) : NONE;

/** Its state, with the reason when it was revoked. */
function stateText(c: UserCapability): string {
  const state = userCapabilityLifecycle(c);
  const label = LIFECYCLE_BADGE[state].label;
  return state === "revoked" && c.revocationReason
    ? `${label}: ${c.revocationReason}`
    : label;
}

/**
 * The table's columns: the header it shows and the text an export writes,
 * absolute times where the cells say "in 3 minutes".
 */
const TABLE: TableColumns<UserCapability, Column | "may" | "grant"> = {
  application: { header: "Application", text: (c) => c.clientId || NONE },
  may: {
    header: "May",
    text: (c) =>
      `${c.operations.join(", ") || NONE} on ${c.audience.join(", ") || NONE}`,
  },
  state: { header: "State", text: stateText },
  issued: { header: "Issued", text: (c) => when(c.issuedAt) },
  expires: { header: "Expires", text: (c) => when(c.expiresAt) },
  grant: { header: "Grant", text: (c) => c.grantId || NONE },
};

const SEARCH_IN = (c: UserCapability) => [
  c.clientId,
  c.operations.join(" "),
  c.audience.join(" "),
  c.revocationReason,
];

export function UserCapabilities({
  userName,
  own,
}: {
  /** The user's resource name, tenants/<tenant>/users/<user>. */
  userName: string;
  /** The signed-in user's own, which changes the wording and the links. */
  own: boolean;
}) {
  // A grant's page links here with its id: what revoking it revokes.
  const [grant, setGrant] = useUrlState(GRANT_FILTER, "");
  const facets = useServerFacets(
    USER_CAPABILITY_FACETS,
    USER_CAPABILITIES_TABLE,
    TABLE_IDS.userCapabilities,
  );
  const states = useMemo(
    () => statesFor(facets.selection[STATE_FACET] ?? []),
    [facets.selection],
  );
  const listing = { userName, grant, states };
  const query = useInfiniteQuery(userCapabilitiesQuery(listing));
  const rows = useMemo(
    () => query.data?.pages.flatMap((p) => p.capabilities) ?? [],
    [query.data],
  );
  const view = useTableView(rows, {
    text: SEARCH_IN,
    accessors: SORT_BY,
    url: USER_CAPABILITIES_TABLE,
  });
  const sortProps = { current: view.sort, onSort: view.toggleSort };
  const tenant = userTenant(userName);
  const user = userName.split("/").at(-1) ?? "";
  const grantLink = (id: string) =>
    own ? ownGrantHref(id) : tenant ? grantHref(tenant, user, id) : null;
  const activeOnly = showsActiveOnly(facets.selection);
  const { controls } = facets;
  const facetControls = useMemo(
    () => controls(NO_COUNTS, FACET_COUNTING.withheld),
    [controls],
  );

  if (query.isError) {
    return (
      <ListLoadError
        what="the capabilities"
        reason={errorMessage(query.error, "the request failed")}
        error={query.error}
        onRetry={() => void query.refetch()}
      />
    );
  }

  return (
    <div className="space-y-3">
      <TableToolbar
        query={view.query}
        onQueryChange={view.setQuery}
        placeholder="Search by application, operation or plane…"
        searchLabel="Search capabilities"
        facets={facetControls}
        savedFacets={facets.saved}
        count={
          query.isPending
            ? undefined
            : { shown: view.rows.length, total: rows.length }
        }
        csv={pagedCsvExport({
          name: TABLE_IDS.userCapabilities,
          columns: exportColumns(TABLE),
          shown: view.rows,
          more: query.hasNextPage,
          fetchPage: userCapabilitiesExportPages(listing),
          view: view.apply,
        })}
      />
      {grant ? (
        <div className="flex flex-wrap items-center gap-2 text-sm">
          <span className="text-muted-foreground">One grant&apos;s</span>
          <code className="font-mono text-xs break-all">{grant}</code>
          <Button variant="ghost" size="sm" onClick={() => setGrant("")}>
            Every grant
          </Button>
        </div>
      ) : null}
      <Card className="@container p-0">
        <Table>
          <TableHeader>
            <TableRow>
              <SortableHead
                label={TABLE.application.header}
                column="application"
                {...sortProps}
              />
              <TableHead>{TABLE.may.header}</TableHead>
              <SortableHead
                label={TABLE.state.header}
                column="state"
                {...sortProps}
              />
              <SortableHead
                label={TABLE.issued.header}
                column="issued"
                className="hidden @xl:table-cell"
                {...sortProps}
              />
              <SortableHead
                label={TABLE.expires.header}
                column="expires"
                {...sortProps}
              />
              <TableHead className="hidden @2xl:table-cell">
                {TABLE.grant.header}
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
                icon={IdentificationIcon}
                what="capabilities"
                {...lifecycleEmpty({
                  what: "capabilities",
                  searched: view.query !== "",
                  narrowed:
                    grant !== "" ||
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
                  setGrant("");
                }}
                purpose={`An agent ${own ? "you connect" : "this user connects"} through OAuth — to the MCP server, say — gets one here each time it exchanges its token.`}
              />
            ) : (
              view.rows.map((c) => {
                const state = userCapabilityLifecycle(c);
                const link = c.grantId ? grantLink(c.grantId) : null;
                return (
                  <TableRow key={c.id}>
                    <TableCell
                      className={cn(T.code, "whitespace-normal break-all")}
                    >
                      {c.clientId || "—"}
                    </TableCell>
                    <TableCell className="whitespace-normal">
                      <span className={T.code}>
                        {c.operations.join(", ") || "—"}
                      </span>
                      <span className="block text-xs text-muted-foreground">
                        on {c.audience.join(", ") || "—"}
                      </span>
                    </TableCell>
                    <TableCell className="whitespace-normal">
                      <LifecycleBadge state={state} />
                      {state === "revoked" && c.revocationReason ? (
                        <span className="block text-xs text-muted-foreground">
                          {c.revocationReason}
                        </span>
                      ) : null}
                    </TableCell>
                    <TableCell className="hidden @xl:table-cell">
                      <RelativeTime ts={c.issuedAt} />
                    </TableCell>
                    <TableCell>
                      <RelativeTime ts={c.expiresAt} />
                    </TableCell>
                    <TableCell className="hidden @2xl:table-cell">
                      {link ? (
                        <Link
                          href={link}
                          className="text-primary hover:underline"
                        >
                          Open grant
                        </Link>
                      ) : (
                        "—"
                      )}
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
    </div>
  );
}
