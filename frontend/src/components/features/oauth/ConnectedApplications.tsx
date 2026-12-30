"use client";

import { exportColumns, type TableColumns } from "@/lib/table/columns";
import { csvExport } from "@/lib/table/csv";
import { formatTimestampUTC } from "@/lib/format/timestamp";
import { useState } from "react";
import Link from "next/link";
import { KeyIcon, TrashIcon } from "@heroicons/react/24/outline";
import { useQuery } from "@tanstack/react-query";
import { timestampDate } from "@bufbuild/protobuf/wkt";

import { userClient } from "@/lib/connect/client";
import { Card } from "@/components/ui/Card";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { HelpTip } from "@/components/ui/HelpTip";
import { EmptyTableRow } from "@/components/ui/EmptyState";
import { ListLoadError } from "@/components/ui/ListLoadError";
import { DetailPanel } from "@/components/ui/DetailPanel";
import {
  RecordField,
  RecordFields,
  openableRow,
} from "@/components/ui/RecordDialog";
import { Skeleton } from "@/components/ui/Skeleton";
import { SortableHead } from "@/components/ui/SortHeader";
import { LifecycleBadge } from "@/components/ui/LifecycleBadge";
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
import { RelativeTime } from "@/components/RelativeTime";
import { Timestamp } from "@/components/Timestamp";
import {
  OAuthGrant_State,
  type OAuthGrant,
} from "@/gen/paladin/iam/v1/user_service_pb";
import { errorMessage } from "@/hooks/errorContract";
import { useDetailPanel } from "@/hooks/useDetailPanel";
import { OAUTH_GRANTS_TABLE, grantCapabilitiesHref } from "@/lib/oauthGrants";
import { audienceSubject } from "@/lib/capability/planes";
import { oauthGrantsKey } from "@/lib/queries/oauthGrants";
import {
  activeCapabilitiesQuery,
  activeCapabilitiesText,
} from "@/lib/queries/userCapabilities";
import { userTenant } from "@/lib/userPath";
import { myCapabilitiesHref } from "@/lib/userCapabilities";
import { useTableView } from "@/hooks/useTableView";
import { useTableFacets } from "@/hooks/useTableFacets";
import {
  LIFECYCLE_BADGE,
  lifecycleFacet,
  showsActiveOnly,
  type Lifecycle,
} from "@/lib/table/lifecycle";
import { activeFacets } from "@/lib/table/facets";
import { lifecycleEmpty } from "@/lib/table/lifecycleEmpty";
import type { SortAccessors } from "@/lib/table/view";
import { describeOAuthScope, grantsWrite } from "@/lib/auth/oauthScopes";
import { applicationText, applicationTitle } from "@/lib/oauthClient";
import { LINK_TARGET } from "@/lib/ui/links";
import { T } from "@/lib/ui/typography";
import { cn } from "@/lib/utils";
import { Duration } from "@/components/Duration";
import { TABLE_IDS } from "@/lib/preferences/tableIds";

import { ApplicationName } from "./ApplicationName";
import { RevokeApplicationDialog } from "./RevokeApplicationDialog";

// The columns of the table; the empty and loading rows span them.
const GRANT_COLUMNS = 7;

// A grant's lifecycle state. UNSPECIFIED is a server too old to say, which
// only ever lists live grants.
const LIFECYCLE_OF = {
  [OAuthGrant_State.UNSPECIFIED]: "active",
  [OAuthGrant_State.ACTIVE]: "active",
  [OAuthGrant_State.REVOKED]: "revoked",
  [OAuthGrant_State.EXPIRED]: "expired",
} as const satisfies Record<OAuthGrant_State, Lifecycle>;
const lifecycle = (g: OAuthGrant): Lifecycle => LIFECYCLE_OF[g.state];
const isActive = (g: OAuthGrant) => lifecycle(g) === "active";
const GRANT_FACETS = [lifecycleFacet(lifecycle)];
// Kept whole while the first read is in flight, so the facets' memos hold.
const NO_GRANTS: readonly OAuthGrant[] = [];
/** Revoking all is offered from this many live grants. */
const REVOKE_ALL_FROM = 2;

type GrantColumn =
  "application" | "access" | "state" | "plane" | "granted" | "used";
const ms = (t: OAuthGrant["grantedAt"]) =>
  t ? timestampDate(t).getTime() : undefined;
const SORT_BY: SortAccessors<OAuthGrant, GrantColumn> = {
  application: applicationTitle,
  access: (g) => access(g).label,
  state: (g) => LIFECYCLE_BADGE[lifecycle(g)].label,
  plane: (g) => audienceSubject(g.audience),
  granted: (g) => ms(g.grantedAt),
  used: (g) => ms(g.refreshedAt),
};
const SEARCH_IN = (g: OAuthGrant) => [
  g.clientName,
  g.clientId,
  g.audience,
  audienceSubject(g.audience),
  g.scopes.join(" "),
  g.scopes.map(describeOAuthScope).join(" "),
  LIFECYCLE_BADGE[lifecycle(g)].label,
];
const COL_PLANE = cn("hidden @lg:table-cell", SHOWN_IN_CARD);
const COL_GRANTED = cn("hidden @2xl:table-cell", SHOWN_IN_CARD);
const COL_REFRESHED = cn("hidden @xl:table-cell", SHOWN_IN_CARD);

// A grant's access, as its badge names it: whether it may write.
const ACCESS = {
  write: { label: "read & write", variant: "warning" },
  read: { label: "read only", variant: "outline" },
} as const;

function access(g: OAuthGrant) {
  return grantsWrite(g.scopes) ? ACCESS.write : ACCESS.read;
}

/** Stands for a time a grant does not have. */
const NONE = "—";
const when = (t: OAuthGrant["grantedAt"]) => (t ? formatTimestampUTC(t) : NONE);

/**
 * The grants table's columns: the header it shows and the text an export
 * writes, absolute times where the cells say "3 hours ago".
 */
const GRANT_TABLE: TableColumns<OAuthGrant, GrantColumn | "actions"> = {
  application: { header: "Application", text: applicationText },
  access: { header: "Access", text: (g) => access(g).label },
  state: { header: "State", text: (g) => LIFECYCLE_BADGE[lifecycle(g)].label },
  plane: { header: "Reaches", text: (g) => audienceSubject(g.audience) },
  granted: { header: "Granted", text: (g) => when(g.grantedAt) },
  used: { header: "Last refreshed", text: (g) => when(g.refreshedAt) },
  actions: { header: "Actions" },
};

/**
 * The OAuth clients a user has let in — agents and apps that authorized at
 * /oauth/authorize — one per row, opening to the whole grant, and a way to cut
 * each off (ADR-0035). Ending a grant stops its refresh tokens at once; an
 * access token the client already holds lives out its few minutes.
 */
export function ConnectedApplications({
  userName,
  own,
}: {
  /** The user's resource name, tenants/<tenant>/users/<user>. */
  userName: string;
  /** The signed-in user's own grants, which changes the wording only. */
  own: boolean;
}) {
  // The open grant is in the URL, so its address links to it.
  const detail = useDetailPanel(undefined, OAUTH_GRANTS_TABLE);
  // The grants the open confirmation revokes, as they were when it was opened:
  // the list reads again behind it.
  const [revoking, setRevoking] = useState<readonly OAuthGrant[]>([]);
  const query = useQuery({
    queryKey: oauthGrantsKey(userName),
    queryFn: ({ signal }) =>
      userClient.listOAuthGrants(
        { name: userName, includeInactive: true },
        { signal },
      ),
    enabled: !!userName,
  });
  const grants = query.data?.grants ?? NO_GRANTS;
  const activeCapabilities = useQuery(activeCapabilitiesQuery(userName)).data;
  // Every live one, whatever the search and the filters leave.
  const live = grants.filter(isActive);
  const facets = useTableFacets(
    grants,
    GRANT_FACETS,
    OAUTH_GRANTS_TABLE,
    TABLE_IDS.connectedApplications,
  );
  const view = useTableView(facets.rows, {
    text: SEARCH_IN,
    accessors: SORT_BY,
    url: OAUTH_GRANTS_TABLE,
  });
  const sortProps = { current: view.sort, onSort: view.toggleSort };
  const activeOnly = showsActiveOnly(facets.selection);
  // Read from every grant, not the rows the facets leave: a link may name an
  // ended grant the default filter hides.
  const opened = grants.find((g) => g.id === detail.openId) ?? null;
  // A grant leads to its capabilities: an operator's to the tenant's list, a
  // user's own to theirs, which needs no admin plane.
  const tenant = userTenant(userName);
  const capabilitiesOf = (grant: string) =>
    own
      ? myCapabilitiesHref(grant)
      : tenant
        ? grantCapabilitiesHref(tenant, grant)
        : null;

  return (
    <>
      {query.isError ? (
        <ListLoadError
          what="the connected applications"
          reason={errorMessage(query.error, "the request failed")}
          error={query.error}
          onRetry={() => void query.refetch()}
        />
      ) : (
        <div className="space-y-3">
          <TableToolbar
            query={view.query}
            onQueryChange={view.setQuery}
            placeholder="Search by application, reach or scope…"
            searchLabel="Search connected applications"
            facets={facets.controls}
            savedFacets={facets.saved}
            count={
              query.isPending
                ? undefined
                : { shown: view.rows.length, total: grants.length }
            }
            csv={csvExport(
              TABLE_IDS.connectedApplications,
              exportColumns(GRANT_TABLE),
              view.rows,
            )}
            actions={
              live.length >= REVOKE_ALL_FROM ? (
                <Button variant="outline" onClick={() => setRevoking(live)}>
                  Revoke all…
                </Button>
              ) : null
            }
          />
          <Card className="p-0">
            <Table>
              <TableHeader>
                <TableRow>
                  <SortableHead
                    label={GRANT_TABLE.application.header}
                    column="application"
                    {...sortProps}
                  />
                  <SortableHead
                    label={GRANT_TABLE.access.header}
                    column="access"
                    {...sortProps}
                  />
                  <SortableHead
                    label={GRANT_TABLE.state.header}
                    column="state"
                    {...sortProps}
                  />
                  <SortableHead
                    label={GRANT_TABLE.plane.header}
                    column="plane"
                    className={COL_PLANE}
                    after={<HelpTip topic="plane" />}
                    {...sortProps}
                  />
                  <SortableHead
                    label={GRANT_TABLE.granted.header}
                    column="granted"
                    className={COL_GRANTED}
                    {...sortProps}
                  />
                  <SortableHead
                    label={GRANT_TABLE.used.header}
                    column="used"
                    className={COL_REFRESHED}
                    {...sortProps}
                  />
                  <TableHead className="w-24 text-right">
                    <span className="sr-only">
                      {GRANT_TABLE.actions.header}
                    </span>
                  </TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {query.isPending ? (
                  <TableRow>
                    <TableCell colSpan={GRANT_COLUMNS}>
                      <Skeleton className="h-8 w-full" />
                    </TableCell>
                  </TableRow>
                ) : view.rows.length === 0 ? (
                  <EmptyTableRow
                    colSpan={GRANT_COLUMNS}
                    icon={KeyIcon}
                    what="applications"
                    {...lifecycleEmpty({
                      what: "applications",
                      searched: view.query !== "",
                      narrowed:
                        !activeOnly && activeFacets(facets.selection) > 0,
                      loaded: grants.length,
                      showEnded:
                        activeOnly && grants.length > 0
                          ? facets.clear
                          : undefined,
                    })}
                    onClearFilters={() => {
                      view.setQuery("");
                      facets.clear();
                    }}
                    purpose={`An agent ${own ? "you let" : "this user lets"} in through OAuth, such as one connected to the MCP server, appears here.`}
                  />
                ) : (
                  view.rows.map((g) => (
                    <TableRow
                      key={g.id}
                      {...openableRow(() => detail.open(g.id))}
                      {...detail.rowProps(g.id)}
                    >
                      <TableCell className="whitespace-normal">
                        <ApplicationName client={g} />
                        <GrantedScopes grant={g} className={T.hint} />
                        {isActive(g) ? (
                          <CapabilitiesLink
                            href={capabilitiesOf(g.id)}
                            count={activeCapabilitiesText(
                              activeCapabilities,
                              g.id,
                            )}
                          />
                        ) : null}
                      </TableCell>
                      <TableCell>
                        <Badge variant={access(g).variant}>
                          {access(g).label}
                        </Badge>
                      </TableCell>
                      <TableCell>
                        <LifecycleBadge state={lifecycle(g)} />
                      </TableCell>
                      <TableCell className={cn(COL_PLANE, "whitespace-normal")}>
                        {audienceSubject(g.audience)}
                      </TableCell>
                      <TableCell className={COL_GRANTED}>
                        <RelativeTime ts={g.grantedAt} />
                      </TableCell>
                      <TableCell className={COL_REFRESHED}>
                        <RelativeTime ts={g.refreshedAt} />
                      </TableCell>
                      <TableCell className="text-right">
                        {/* An ended grant has nothing left to revoke. */}
                        {isActive(g) ? (
                          <Button
                            variant="outline"
                            size="sm"
                            onClick={() => setRevoking([g])}
                          >
                            Revoke…
                          </Button>
                        ) : null}
                      </TableCell>
                    </TableRow>
                  ))
                )}
              </TableBody>
            </Table>
          </Card>
        </div>
      )}

      <ApplicationPanel
        id={detail.openId}
        grant={opened}
        capabilitiesHref={opened ? capabilitiesOf(opened.id) : null}
        loading={query.isPending}
        failed={query.isError}
        onClose={detail.close}
        onRevoke={(g) => setRevoking([g])}
      />

      <RevokeApplicationDialog
        userName={userName}
        grants={revoking}
        onClose={() => setRevoking([])}
      />
    </>
  );
}

/** What a grant's scopes let the application do, in words. */
function GrantedScopes({
  grant,
  className,
}: {
  grant: OAuthGrant;
  className?: string;
}) {
  return (
    <ul className={cn("space-y-0.5", className)}>
      {grant.scopes.length === 0 ? (
        <li>No scope</li>
      ) : (
        grant.scopes.map((s) => <li key={s}>{describeOAuthScope(s)}</li>)
      )}
    </ul>
  );
}

/** Leads to what a grant's application holds, counted where that is known. */
function CapabilitiesLink({
  href,
  count,
}: {
  href: string | null;
  count: string | null;
}) {
  if (!href) return null;
  return (
    <Link
      href={href}
      className={cn(LINK_TARGET, "text-xs text-primary hover:underline")}
    >
      {count ?? "Capabilities"}
    </Link>
  );
}

/**
 * One grant, in a panel beside the list, with its revoke along the bottom
 * while it is live. The list holds every grant the user has, ended ones too,
 * so a linked one it does not hold has been purged.
 */
function ApplicationPanel({
  id,
  grant,
  capabilitiesHref,
  loading,
  failed,
  onClose,
  onRevoke,
}: {
  /** The grant to show; null keeps the panel closed. */
  id: string | null;
  grant: OAuthGrant | null;
  /** The capabilities exchanged under the grant; null where none are shown. */
  capabilitiesHref: string | null;
  /** The list is still being read, so a missing grant may yet arrive. */
  loading: boolean;
  /** The list could not be read, so nothing says whether the grant exists. */
  failed: boolean;
  onClose: () => void;
  /** Asks to revoke the grant shown; the page confirms it. */
  onRevoke: (grant: OAuthGrant) => void;
}) {
  return (
    <DetailPanel
      open={!!id}
      onClose={onClose}
      rowId={id}
      title="Connected application"
      identifier={grant?.clientId}
      description={grant ? undefined : (id ?? undefined)}
      footer={
        grant && isActive(grant) ? (
          <Button
            variant="destructive"
            size="sm"
            onClick={() => onRevoke(grant)}
          >
            <TrashIcon className="size-4" />
            Revoke access…
          </Button>
        ) : null
      }
    >
      {grant ? (
        <RecordFields>
          {grant.clientName ? (
            <RecordField label="Calls itself">{grant.clientName}</RecordField>
          ) : null}
          <RecordField label="Access">
            <Badge variant={access(grant).variant}>{access(grant).label}</Badge>
          </RecordField>
          <RecordField label="State">
            <LifecycleBadge state={lifecycle(grant)} />
          </RecordField>
          <RecordField label="Can do">
            <GrantedScopes grant={grant} />
          </RecordField>
          <RecordField label="Reaches">
            {audienceSubject(grant.audience)}
          </RecordField>
          <RecordField label="Audience" mono>
            {grant.audience}
          </RecordField>
          <RecordField label="Granted">
            <Timestamp ts={grant.grantedAt} />
          </RecordField>
          <RecordField label="Last refreshed">
            <Timestamp ts={grant.refreshedAt} />
          </RecordField>
          <RecordField label="Expires">
            <Timestamp ts={grant.expiresAt} />
          </RecordField>
          <RecordField label="Valid for">
            <Duration from={grant.grantedAt} to={grant.expiresAt} />
          </RecordField>
          {capabilitiesHref ? (
            <RecordField label="Capabilities">
              <Link
                href={capabilitiesHref}
                className={cn(LINK_TARGET, "text-primary hover:underline")}
              >
                Exchanged under this grant
              </Link>
            </RecordField>
          ) : null}
        </RecordFields>
      ) : (
        <p className={T.hint}>
          {loading
            ? "Reading the grant…"
            : failed
              ? "The grants could not be read."
              : "No grant has this id: it has ended and its tokens are purged."}
        </p>
      )}
    </DetailPanel>
  );
}
