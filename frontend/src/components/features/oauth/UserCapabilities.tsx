"use client";

// The capabilities acting on a user's behalf: what each agent the user let in
// through OAuth may do as them, and until when. Read from IAM, so it works
// without the admin plane; the states narrow the listing on the server, the
// search the rows read.
import { useMemo, useState } from "react";
import Link from "next/link";
import { useInfiniteQuery } from "@tanstack/react-query";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import { IdentificationIcon } from "@heroicons/react/24/outline";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/Card";
import { EmptyTableRow } from "@/components/ui/EmptyState";
import { HelpTip } from "@/components/ui/HelpTip";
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
import type { UserCapability } from "@/gen/paladin/iam/v1/user_service_pb";
import { errorMessage } from "@/hooks/errorContract";
import { useServerFacets } from "@/hooks/useTableFacets";
import { useTableView } from "@/hooks/useTableView";
import { textParam, useUrlState } from "@/hooks/useUrlState";
import { doesMoreThanRead } from "@/lib/capability/operations";
import { audienceSubject } from "@/lib/capability/planes";
import { limitsText, objectReach } from "@/lib/capability/userCapabilityReach";
import { formatCount } from "@/lib/format/locale";
import { applicationText } from "@/lib/oauthClient";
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
import { LINK_TARGET } from "@/lib/ui/links";
import { T } from "@/lib/ui/typography";
import { cn } from "@/lib/utils";
import { TABLE_IDS } from "@/lib/preferences/tableIds";

import { ApplicationName } from "./ApplicationName";
import {
  RevokeApplicationDialog,
  type RevocableGrant,
} from "./RevokeApplicationDialog";

// The columns of the table; the empty and loading rows span them.
const COLUMNS = 4;
const COL_ISSUED = cn("hidden @xl:table-cell", SHOWN_IN_CARD);
/** The rows an application shows before the rest are asked for. */
const GROUP_SHOWN = 3;
// The state facet's id, whose choices become the states asked for.
const STATE_FACET = USER_CAPABILITY_FACETS[0].id;
// The facets are not counted: the listing pages, and a count would take a
// read of every page.
const NO_COUNTS = new Map();
const GRANT_FILTER = textParam(USER_CAPABILITIES_GRANT_PARAM);

type Column = "state" | "issued" | "expires";
const ms = (t: UserCapability["issuedAt"]) =>
  t ? timestampDate(t).getTime() : undefined;
const SORT_BY: SortAccessors<UserCapability, Column> = {
  state: (c) => LIFECYCLE_BADGE[userCapabilityLifecycle(c)].label,
  issued: (c) => ms(c.issuedAt),
  expires: (c) => ms(c.expiresAt),
};
/** Stands for a value a capability does not have. */
const NONE = "—";
const when = (t: UserCapability["issuedAt"]) =>
  t ? formatTimestampUTC(t) : NONE;

/** What it reaches, in words. */
const subjects = (c: UserCapability) =>
  c.audience.map(audienceSubject).join(", ") || NONE;

/** The capabilities one application holds under one grant. */
interface Group {
  key: string;
  clientId: string;
  clientName: string;
  grantId: string;
  rows: UserCapability[];
}

/** The rows by application and grant, each where its first row stands. */
function groupsOf(rows: readonly UserCapability[]): Group[] {
  const groups = new Map<string, Group>();
  for (const c of rows) {
    const key = `${c.clientId} ${c.grantId}`;
    const group = groups.get(key);
    if (group) group.rows.push(c);
    else {
      const { clientId, clientName, grantId } = c;
      groups.set(key, { key, clientId, clientName, grantId, rows: [c] });
    }
  }
  return [...groups.values()];
}

/** The expiry furthest off, so when the application is out if left alone. */
const latestExpiry = (rows: readonly UserCapability[]) =>
  rows.reduce<UserCapability["expiresAt"]>(
    (last, c) =>
      (ms(c.expiresAt) ?? 0) > (ms(last) ?? 0) ? c.expiresAt : last,
    undefined,
  );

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
const TABLE: TableColumns<
  UserCapability,
  Column | "application" | "may" | "reach" | "limits" | "grant"
> = {
  application: {
    header: "Application",
    text: (c) => (c.clientId ? applicationText(c) : NONE),
  },
  may: {
    header: "Can do",
    text: (c) => `${c.operations.join(", ") || NONE} on ${subjects(c)}`,
  },
  reach: {
    header: "Resources",
    text: (c) => [...c.resourcePrefixes, ...c.resourceUris].join(" ") || NONE,
  },
  limits: { header: "Limits", text: (c) => limitsText(c) ?? NONE },
  state: { header: "State", text: stateText },
  issued: { header: "Issued", text: (c) => when(c.issuedAt) },
  expires: { header: "Expires", text: (c) => when(c.expiresAt) },
  grant: { header: "Grant", text: (c) => c.grantId || NONE },
};

const SEARCH_IN = (c: UserCapability) => [
  c.clientName,
  c.clientId,
  c.operations.join(" "),
  c.audience.join(" "),
  subjects(c),
  c.resourcePrefixes.join(" "),
  c.resourceUris.join(" "),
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
  const groups = useMemo(() => groupsOf(view.rows), [view.rows]);
  const [revoking, setRevoking] = useState<readonly RevocableGrant[]>([]);
  const activeOnly = showsActiveOnly(facets.selection);
  const { controls } = facets;
  const facetControls = useMemo(
    () => controls(NO_COUNTS, FACET_COUNTING.withheld),
    [controls],
  );

  // Not under an open confirmation, which would lose the reason it failed.
  if (query.isError && revoking.length === 0) {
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
        placeholder="Search by application, operation or reach…"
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
          <span className="flex items-center gap-1 text-muted-foreground">
            One grant&apos;s
            <HelpTip topic="grant" />
          </span>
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
              <TableHead>{TABLE.may.header}</TableHead>
              <SortableHead
                label={TABLE.state.header}
                column="state"
                {...sortProps}
              />
              <SortableHead
                label={TABLE.issued.header}
                column="issued"
                className={COL_ISSUED}
                {...sortProps}
              />
              <SortableHead
                label={TABLE.expires.header}
                column="expires"
                {...sortProps}
              />
            </TableRow>
          </TableHeader>
          {groups.length === 0 ? (
            <TableBody>
              {query.isPending ? (
                <TableRow>
                  <TableCell colSpan={COLUMNS}>
                    <Skeleton className="h-8 w-full" />
                  </TableCell>
                </TableRow>
              ) : (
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
                  purpose={`One appears here when an agent ${own ? "you" : "this user"} connected starts working.`}
                />
              )}
            </TableBody>
          ) : (
            groups.map((g) => (
              <CapabilityGroup
                key={g.key}
                group={g}
                tenant={tenant ?? ""}
                partial={query.hasNextPage}
                grantHref={g.grantId ? grantLink(g.grantId) : null}
                onRevoke={() =>
                  setRevoking([
                    {
                      id: g.grantId,
                      clientId: g.clientId,
                      clientName: g.clientName,
                    },
                  ])
                }
              />
            ))
          )}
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
      <RevokeApplicationDialog
        userName={userName}
        grants={revoking}
        onClose={() => setRevoking([])}
      />
    </div>
  );
}

/**
 * One application's capabilities under a heading that counts them. A busy
 * agent takes a new one every few minutes, so only the first few show.
 */
function CapabilityGroup({
  group,
  tenant,
  partial,
  grantHref: href,
  onRevoke,
}: {
  group: Group;
  /** The user's tenant, whose objects are named by collection. */
  tenant: string;
  /** More pages remain, so the count is of what was read. */
  partial: boolean;
  /** The grant they came from; null where it is not known. */
  grantHref: string | null;
  onRevoke: () => void;
}) {
  const [all, setAll] = useState(false);
  const { rows, grantId } = group;
  const shown = all ? rows : rows.slice(0, GROUP_SHOWN);
  const name = applicationText(group);
  const count = `${formatCount(rows.length)} ${rows.length === 1 ? "capability" : "capabilities"}${partial ? " loaded" : ""}`;
  const toggle = all
    ? `Show the first ${formatCount(GROUP_SHOWN)}`
    : `Show all ${formatCount(rows.length)}`;
  // Ended ones alone leave nothing to stop here; the grant's page can.
  const revocable =
    grantId !== "" && rows.some((c) => userCapabilityLifecycle(c) === "active");
  return (
    <TableBody>
      <TableRow>
        <TableHead
          scope="rowgroup"
          colSpan={COLUMNS}
          className="h-auto py-2 whitespace-normal @max-md:block"
        >
          <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
            <div className="min-w-0 flex-1">
              <ApplicationName client={group} />
              <span className={cn(T.hint, "block")}>
                {count}, the last expiring{" "}
                <RelativeTime ts={latestExpiry(rows)} />
              </span>
            </div>
            {href ? (
              <Link
                href={href}
                className={cn(LINK_TARGET, "text-primary hover:underline")}
              >
                Open grant
              </Link>
            ) : null}
            {revocable ? (
              <Button
                variant="outline"
                size="sm"
                aria-label={`Revoke application ${name}…`}
                onClick={onRevoke}
              >
                Revoke application…
              </Button>
            ) : null}
          </div>
        </TableHead>
      </TableRow>
      {shown.map((c) => (
        <CapabilityRow key={c.id} cap={c} tenant={tenant} />
      ))}
      {rows.length > GROUP_SHOWN ? (
        <TableRow>
          <TableCell colSpan={COLUMNS}>
            <Button
              variant="ghost"
              size="sm"
              aria-expanded={all}
              onClick={() => setAll((v) => !v)}
            >
              {toggle}
            </Button>
          </TableCell>
        </TableRow>
      ) : null}
    </TableBody>
  );
}

function CapabilityRow({
  cap: c,
  tenant,
}: {
  cap: UserCapability;
  tenant: string;
}) {
  const state = userCapabilityLifecycle(c);
  const reach = objectReach(c, tenant);
  const limits = limitsText(c);
  return (
    <TableRow>
      <TableCell className="whitespace-normal">
        <span className="flex flex-wrap gap-1">
          {c.operations.length === 0
            ? NONE
            : c.operations.map((op) => (
                <Badge
                  key={op}
                  variant={doesMoreThanRead(op) ? "warning" : "outline"}
                >
                  {op}
                </Badge>
              ))}
        </span>
        <span className="block text-xs text-muted-foreground">
          on {subjects(c)}
        </span>
        {reach ? (
          <span className="block text-xs wrap-anywhere text-muted-foreground">
            Reaches {reach}
          </span>
        ) : null}
        {limits ? (
          <span className="block text-xs text-muted-foreground">
            With {limits}
          </span>
        ) : null}
      </TableCell>
      <TableCell className="whitespace-normal">
        <LifecycleBadge state={state} />
        {state === "revoked" && c.revocationReason ? (
          <span className="block text-xs text-muted-foreground">
            {c.revocationReason}
          </span>
        ) : null}
      </TableCell>
      <TableCell className={COL_ISSUED}>
        <RelativeTime ts={c.issuedAt} />
      </TableCell>
      <TableCell>
        <RelativeTime ts={c.expiresAt} />
      </TableCell>
    </TableRow>
  );
}
