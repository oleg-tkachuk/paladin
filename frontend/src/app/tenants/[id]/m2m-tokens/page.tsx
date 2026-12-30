"use client";

import { RefreshButton } from "@/components/ui/RefreshButton";
import { usePageAction } from "@/context/ActionsContext";
import { CREATE_ACTION } from "@/lib/paletteActions";
import { listAllPages } from "@/lib/listAllPages";
import { API_PAGE_SIZE_MAX } from "@/constants";
import { useTenantChangesBlocked } from "../tenant-context";
import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  ArrowPathIcon,
  EyeIcon,
  KeyIcon,
  PlusIcon,
  TrashIcon,
} from "@heroicons/react/24/outline";

import { ListBody, ListPage } from "@/components/layout/templates/ListPage";
import { lifecycleEmpty } from "@/lib/table/lifecycleEmpty";
import { activeFacets } from "@/lib/table/facets";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { Checkbox } from "@/components/ui/checkbox";
import {
  DropdownMenuItem,
  DropdownMenuSeparator,
} from "@/components/ui/dropdown-menu";
import { HelpTip } from "@/components/ui/HelpTip";
import { RowMenu } from "@/components/ui/RowMenu";
import { SelectionBar } from "@/components/ui/SelectionBar";
import {
  Table,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { SortableHead } from "@/components/ui/SortHeader";
import { TableToolbar } from "@/components/ui/TableToolbar";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import { useTableView } from "@/hooks/useTableView";
import { PAGE_TABLE } from "@/lib/table/urlState";
import { useTableFacets } from "@/hooks/useTableFacets";
import { useTablePage } from "@/hooks/useTablePage";
import { TablePagination } from "@/components/ui/TablePagination";
import {
  LIFECYCLE_BADGE,
  lifecycleFacet,
  showsActiveOnly,
} from "@/lib/table/lifecycle";
import type { SortAccessors } from "@/lib/table/view";
import { useNotification } from "@/components/ui/Notification";
import { useTenant } from "../tenant-context";
import { apiTokenClient } from "@/lib/connect/client";
import { cn } from "@/lib/utils";
import { T } from "@/lib/ui/typography";
import type { APIToken } from "@/gen/paladin/admin/v1/api_token_service_pb";
import { errorMessage } from "@/hooks/errorContract";
import {
  isRevoked,
  scopesText,
  shownPrefix,
  tokenLabel,
  tokenLifecycle,
} from "./_constants";
import { CreateTokenDialog } from "./CreateTokenDialog";
import { RevokeTokenDialog } from "./RevokeTokenDialog";
import {
  TokenRecordPanel,
  TokenStatus,
  TokenUsage,
  type UsageSnap,
} from "./TokenRecordPanel";
import { openableRow } from "@/components/ui/RecordDialog";
import { useDetailPanel } from "@/hooks/useDetailPanel";
import { Timestamp } from "@/components/Timestamp";
import { TableScope } from "@/components/ui/TableScope";
import { exportColumns, type TableColumns } from "@/lib/table/columns";
import { csvExport, scopedListName } from "@/lib/table/csv";
import { formatTimestampUTC } from "@/lib/format/timestamp";
import { TABLE_IDS } from "@/lib/preferences/tableIds";

/** This list's id in the user's table preferences. */
const TABLE_ID = TABLE_IDS.m2mTokens;

// Optional columns appear by the width of the table's card (see Table):
// least useful goes first, so Status and the actions menu always fit.
const COL_PREFIX = "hidden @md:table-cell";
const COL_PLANES = "hidden @2xl:table-cell";
const COL_EXPIRES = "hidden @3xl:table-cell";
const COL_RATE = "hidden @4xl:table-cell";
const COL_LAST_USED = "hidden @5xl:table-cell";
const COL_USAGE = "hidden @6xl:table-cell";

type UsageMap = Map<string, UsageSnap>;
const EMPTY_USAGE: UsageMap = new Map();

// The columns of the table; the placeholder rows span them.
const TOKEN_COLUMNS = 10;

type TokenColumn =
  "prefix" | "name" | "audience" | "rate" | "used" | "expires" | "status";
const at = (t: APIToken["expiresAt"]) => (t ? timestampDate(t) : undefined);
const TOKEN_SORT: SortAccessors<APIToken, TokenColumn> = {
  prefix: (t) => t.prefix,
  name: (t) => t.displayName || undefined,
  audience: (t) => t.audience.join(" ") || undefined,
  // An unlimited token sorts as the most generous.
  rate: (t) =>
    t.rateLimit.case === "rateLimitRpm"
      ? t.rateLimit.value
      : Number.POSITIVE_INFINITY,
  used: (t) => at(t.lastUsedAt),
  expires: (t) => at(t.expiresAt),
  status: (t) => LIFECYCLE_BADGE[tokenLifecycle(t)].label,
};
const TOKEN_FACETS = [lifecycleFacet(tokenLifecycle)];

/** What the rate column says of a token without a rate limit. */
const UNLIMITED_RATE = "∞";
/** What a time column says of a token never used, or one that never expires. */
const NEVER = "never";
const timeOrNever = (ts: APIToken["expiresAt"]) =>
  ts ? formatTimestampUTC(ts) : NEVER;

/**
 * The table's columns, which its header and an export both read. The usage
 * column is a live reading, not a fact of the token, and is not exported.
 */
const COLUMNS: TableColumns<APIToken, TokenColumn | "usage" | "actions"> = {
  prefix: { header: "Prefix", text: (t) => t.prefix },
  name: { header: "Name", text: (t) => t.displayName },
  audience: { header: "Planes", text: (t) => t.audience.join(" ") },
  rate: {
    header: "Rate (rpm)",
    text: (t) =>
      t.rateLimit.case === "rateLimitRpm"
        ? String(t.rateLimit.value)
        : UNLIMITED_RATE,
  },
  usage: { header: "Usage (1m)" },
  used: { header: "Last used", text: (t) => timeOrNever(t.lastUsedAt) },
  expires: { header: "Expires", text: (t) => timeOrNever(t.expiresAt) },
  status: {
    header: "Status",
    text: (t) => LIFECYCLE_BADGE[tokenLifecycle(t)].label,
  },
  actions: { header: "Actions" },
};
const TOKEN_SEARCH = (t: APIToken) => [
  t.displayName,
  t.prefix,
  t.audience.join(" "),
  t.scopes.join(" "),
  t.roles.join(" "),
  LIFECYCLE_BADGE[tokenLifecycle(t)].label,
];

// /m2m-tokens — the tokens services call Paladin with as this tenant.
//
// The surviving M2M token surface: admin/v1.APITokenService tokens (the
// former user-scoped iam.ApiKey / ApiKeyService was removed and unified
// onto this one). These follow the GitHub PAT /
// Stripe / Hatchet pattern: argon2id PHC hash on the server, plaintext
// returned exactly once. Scoped per-tenant + per-audience + per-role,
// optionally rate-limited via a sliding-window counter.
//
//   • List   — APITokenService.ListAPITokens for the active tenant.
//   • Create — APITokenService.CreateAPIToken returns the cleartext token ONCE.
//              Dialog flips into a reveal panel; user must ack before
//              we drop it from memory.
//   • Revoke — APITokenService.RevokeAPIToken; idempotent on the server.
//
//   • Usage  — APITokenService.ListAPITokens with include_usage; sliding-window snapshot
//              of the live tokens. Rendered as
//              weighted / limit with "resets in Xs" subtitle.

export default function M2MTokensPage() {
  const changesBlocked = useTenantChangesBlocked();
  // tenantId comes from the URL (TenantLayout) so platform-admins
  // can issue tokens for any tenant by navigating in. Legacy /m2m-
  // tokens used useScope() (auth-bound), which limited the page
  // to the signed-in tenant.
  const tenant = useTenant();
  const tenantId = tenant.tenantId;
  const { showNotification } = useNotification();

  // ── list state ──────────────────────────────────────────────────────
  // Every token comes, ended ones too: the state facet counts each state
  // over the loaded set, and a count of the live ones alone would say a
  // tenant has no revoked tokens when it was simply not asked. A tenant's
  // tokens are few enough to read whole.
  const tokensQuery = useQuery({
    queryKey: ["m2mTokens", tenantId],
    enabled: !!tenantId,
    retry: false, // queryFn toasts real failures.
    queryFn: async ({ signal }) => {
      try {
        // Every page: a token past the first would be invisible here, and
        // so could not be revoked from the page that lists them.
        const usage: UsageMap = new Map();
        const apiTokens = await listAllPages((pageToken) =>
          apiTokenClient
            .listAPITokens(
              {
                parent: `tenants/${tenantId}`,
                includeRevoked: true,
                includeExpired: true,
                page: { pageSize: API_PAGE_SIZE_MAX, pageToken },
                includeUsage: true,
              },
              { signal },
            )
            .then((r) => {
              const idByName = new Map(r.apiTokens.map((t) => [t.name, t.id]));
              for (const u of r.usage) {
                const id = idByName.get(u.name);
                if (id === undefined) continue;
                usage.set(id, {
                  limitRpm: u.limitRpm,
                  weighted: u.weightedCount,
                  currentBucket: u.currentBucketCount,
                  resetsAtMs: u.windowResetsAt
                    ? Number(u.windowResetsAt.seconds) * 1000
                    : 0,
                });
              }
              return { items: r.apiTokens, next: r.page?.nextPageToken ?? "" };
            }),
        );
        return { tokens: apiTokens, usage };
      } catch (err) {
        showNotification({
          type: "error",
          title: "Load failed",
          message: errorMessage(err, "Failed to list M2M tokens"),
        });
        throw err;
      }
    },
  });
  const tokens = useMemo(
    () => tokensQuery.data?.tokens ?? [],
    [tokensQuery.data],
  );
  const usage = tokensQuery.data?.usage ?? EMPTY_USAGE;
  // When the usage was read: a window's reset counts down from then.
  const readAtMs = tokensQuery.dataUpdatedAt;
  const loading = tokensQuery.isFetching;
  const fetchTokens = () => tokensQuery.refetch();

  // ── create / revoke dialog targets ──────────────────────────────────
  // The dialogs own their own form + RPC; the page only tracks open state.
  const [createOpen, setCreateOpen] = useState(false);
  // The token a new one copies the settings of.
  const [replacing, setReplacing] = useState<APIToken | null>(null);
  const openCreate = (from: APIToken | null) => {
    setReplacing(from);
    setCreateOpen(true);
  };
  // The palette offers the create while this page does.
  usePageAction(
    !changesBlocked
      ? {
          id: CREATE_ACTION.m2mToken,
          label: "New token",
          description: "A machine-to-machine token of this tenant",
          icon: PlusIcon,
          category: "create",
          perform: () => openCreate(null),
        }
      : null,
  );
  const [revoking, setRevoking] = useState<readonly APIToken[]>([]);
  const [selected, setSelected] = useState<ReadonlySet<string>>(new Set());
  // The open token is in the URL, so its panel is a link and survives a
  // reload; it opens beside the list.
  const detail = useDetailPanel();
  const opened = tokens.find((t) => t.id === detail.openId) ?? null;

  const facets = useTableFacets(tokens, TOKEN_FACETS, PAGE_TABLE, TABLE_ID);
  const view = useTableView(facets.rows, {
    text: TOKEN_SEARCH,
    accessors: TOKEN_SORT,
    url: PAGE_TABLE,
    tableId: TABLE_ID,
  });
  const visibleTokens = view.rows;
  const paged = useTablePage(visibleTokens, {
    url: PAGE_TABLE,
    tableId: TABLE_ID,
    resetOn: [view.query, facets.selection],
  });
  // Only what is on this page: one that a search or a turn of the page hides
  // is let go.
  const revocable = paged.rows.filter((t) => tokenLifecycle(t) === "active");
  const chosen = revocable.filter((t) => selected.has(t.id));
  const allChosen = revocable.length > 0 && chosen.length === revocable.length;
  const select = (id: string, on: boolean) =>
    setSelected((s) => {
      const next = new Set(s);
      if (on) next.add(id);
      else next.delete(id);
      return next;
    });
  const activeOnly = showsActiveOnly(facets.selection);
  const sortProps = { current: view.sort, onSort: view.toggleSort };

  return (
    <TableScope id={TABLE_ID} sort={view.sort}>
      <ListPage
        footer={<TablePagination {...paged.pagination} />}
        header={
          <div className="flex flex-wrap items-start justify-between gap-2">
            <div>
              <h2 className="text-lg font-semibold">M2M Tokens</h2>
              <p className={cn(T.helper, "max-w-prose")}>
                Tokens services use to call Paladin as{" "}
                {tenant.displayName || "this tenant"}, each on the planes it
                names.
              </p>
            </div>
            <div className="flex gap-2">
              <RefreshButton
                onClick={() => void fetchTokens()}
                busy={loading}
              />
              <Button
                onClick={() => openCreate(null)}
                disabled={Boolean(changesBlocked)}
                title={changesBlocked ?? undefined}
              >
                <PlusIcon className="size-4" />
                New token
              </Button>
            </div>
          </div>
        }
        toolbar={
          <TableToolbar
            query={view.query}
            onQueryChange={view.setQuery}
            searchLabel="Search M2M tokens"
            placeholder="Search by name, prefix, plane, role or scope…"
            facets={facets.controls}
            savedFacets={facets.saved}
            csv={csvExport(
              scopedListName(tenant.slug || tenantId, TABLE_ID),
              exportColumns(COLUMNS),
              visibleTokens,
            )}
            count={
              tokensQuery.data
                ? { shown: visibleTokens.length, total: tokens.length }
                : undefined
            }
          />
        }
      >
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead className="w-10">
                <Checkbox
                  aria-label="Select every active token shown"
                  checked={allChosen}
                  disabled={revocable.length === 0}
                  onCheckedChange={(on) =>
                    setSelected(
                      new Set(on === true ? revocable.map((t) => t.id) : []),
                    )
                  }
                />
              </TableHead>
              <SortableHead
                label={COLUMNS.prefix.header}
                column="prefix"
                className={cn(COL_PREFIX, "w-35")}
                {...sortProps}
              />
              <SortableHead
                label={COLUMNS.name.header}
                column="name"
                {...sortProps}
              />
              <SortableHead
                label={COLUMNS.audience.header}
                column="audience"
                className={COL_PLANES}
                after={<HelpTip topic="plane" />}
                {...sortProps}
              />
              <SortableHead
                label={COLUMNS.rate.header}
                column="rate"
                className={COL_RATE}
                {...sortProps}
              />
              <TableHead className={cn(COL_USAGE, "w-35")}>
                {COLUMNS.usage.header}
              </TableHead>
              <SortableHead
                label={COLUMNS.used.header}
                column="used"
                className={COL_LAST_USED}
                {...sortProps}
              />
              <SortableHead
                label={COLUMNS.expires.header}
                column="expires"
                className={COL_EXPIRES}
                {...sortProps}
              />
              <SortableHead
                label={COLUMNS.status.header}
                column="status"
                className="w-25"
                {...sortProps}
              />
              <TableHead className="w-12 text-right">
                <span className="sr-only">{COLUMNS.actions.header}</span>
              </TableHead>
            </TableRow>
          </TableHeader>
          <ListBody
            colSpan={TOKEN_COLUMNS}
            loading={loading && visibleTokens.length === 0}
            // "No M2M tokens yet" for a failed list invites creating one that may exist.
            error={
              tokensQuery.isError && !tokensQuery.data
                ? {
                    what: "M2M tokens",
                    reason: errorMessage(tokensQuery.error),
                    error: tokensQuery.error,
                    onRetry: () => void tokensQuery.refetch(),
                  }
                : null
            }
            empty={
              visibleTokens.length === 0
                ? {
                    icon: KeyIcon,
                    what: "M2M tokens",
                    // A search or a state filter can hide every token.
                    ...lifecycleEmpty({
                      what: "M2M tokens",
                      searched: view.query !== "",
                      narrowed:
                        !activeOnly && activeFacets(facets.selection) > 0,
                      loaded: tokens.length,
                      showEnded:
                        activeOnly && tokens.length > 0
                          ? facets.clear
                          : undefined,
                    }),
                    onClearFilters: () => {
                      view.setQuery("");
                      facets.clear();
                    },
                    purpose:
                      "An M2M token lets a service call Paladin as this tenant, on the planes and for the buckets it names.",
                    action: {
                      label:
                        tokens.length > 0
                          ? "New token"
                          : "Create the first token",
                      onClick: () => openCreate(null),
                      disabled: Boolean(changesBlocked),
                      title: changesBlocked ?? undefined,
                    },
                  }
                : null
            }
          >
            {paged.rows.map((t) => {
              const revoked = isRevoked(t);
              const active = tokenLifecycle(t) === "active";
              const row = openableRow(() => detail.open(t.id));
              return (
                <TableRow
                  key={t.id}
                  {...row}
                  {...detail.rowProps(t.id)}
                  className={cn(row.className, "group")}
                  data-state={
                    active && selected.has(t.id) ? "selected" : undefined
                  }
                >
                  <TableCell className="w-10">
                    {active ? (
                      <Checkbox
                        aria-label={`Select ${tokenLabel(t)}`}
                        checked={selected.has(t.id)}
                        onCheckedChange={(on) => select(t.id, on === true)}
                      />
                    ) : null}
                  </TableCell>
                  <TableCell className={COL_PREFIX}>
                    <span className="font-mono text-xs">{shownPrefix(t)}</span>
                  </TableCell>
                  <TableCell className="font-medium whitespace-normal break-words">
                    {t.displayName || (
                      <span className="italic text-muted-foreground">
                        (unnamed)
                      </span>
                    )}
                    {t.scopes.length > 0 ? (
                      <div className="mt-1 flex flex-wrap gap-1">
                        {t.scopes.map((s) => (
                          <Badge
                            key={s}
                            variant="outline"
                            className="font-mono"
                          >
                            {s}
                          </Badge>
                        ))}
                      </div>
                    ) : (
                      <div className={cn("mt-1", T.hint)}>{scopesText(t)}</div>
                    )}
                  </TableCell>
                  <TableCell className={COL_PLANES}>
                    <div className="flex flex-wrap gap-1">
                      {t.audience.map((a) => (
                        <Badge key={a} variant="secondary">
                          {a}
                        </Badge>
                      ))}
                    </div>
                  </TableCell>
                  <TableCell
                    className={cn(COL_RATE, T.code, "text-muted-foreground")}
                  >
                    {t.rateLimit.case === "rateLimitRpm"
                      ? t.rateLimit.value
                      : UNLIMITED_RATE}
                  </TableCell>
                  <TableCell className={cn(COL_USAGE, T.code)}>
                    <TokenUsage
                      revoked={revoked}
                      usage={usage.get(t.id)}
                      readAtMs={readAtMs}
                    />
                  </TableCell>
                  <TableCell
                    className={cn(
                      COL_LAST_USED,
                      T.code,
                      "text-muted-foreground",
                    )}
                  >
                    {t.lastUsedAt ? <Timestamp ts={t.lastUsedAt} /> : NEVER}
                  </TableCell>
                  <TableCell
                    className={cn(COL_EXPIRES, T.code, "text-muted-foreground")}
                  >
                    {t.expiresAt ? <Timestamp ts={t.expiresAt} /> : NEVER}
                  </TableCell>
                  <TableCell>
                    <TokenStatus token={t} />
                  </TableCell>
                  <TableCell className="text-right">
                    <RowMenu label={`Actions for ${tokenLabel(t)}`}>
                      <DropdownMenuItem onSelect={() => detail.open(t.id)}>
                        <EyeIcon className="size-4" />
                        Open token
                      </DropdownMenuItem>
                      <DropdownMenuItem
                        disabled={Boolean(changesBlocked)}
                        onSelect={() => openCreate(t)}
                      >
                        <ArrowPathIcon className="size-4" />
                        Replace…
                      </DropdownMenuItem>
                      {active ? (
                        <>
                          <DropdownMenuSeparator />
                          <DropdownMenuItem
                            variant="destructive"
                            onSelect={() => setRevoking([t])}
                          >
                            <TrashIcon className="size-4" />
                            Revoke…
                          </DropdownMenuItem>
                        </>
                      ) : null}
                    </RowMenu>
                  </TableCell>
                </TableRow>
              );
            })}
          </ListBody>
        </Table>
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
      </ListPage>

      <TokenRecordPanel
        token={opened}
        usage={opened ? usage.get(opened.id) : undefined}
        readAtMs={readAtMs}
        onClose={detail.close}
        onRevoke={(t) => setRevoking([t])}
      />

      {/* ─── Create dialog ───────────────────────────────────────────── */}
      <CreateTokenDialog
        // Its fields open with the replaced token's, so each has its own.
        key={replacing?.id ?? ""}
        replacing={replacing}
        open={createOpen}
        tenantId={tenantId}
        onClose={() => {
          setCreateOpen(false);
          void fetchTokens();
        }}
        onCreated={() => void fetchTokens()}
      />

      {/* ─── Revoke confirm ────────────────────────────────────────── */}
      <RevokeTokenDialog
        tokens={revoking}
        onClose={() => setRevoking([])}
        onRevoked={() => void fetchTokens()}
      />
    </TableScope>
  );
}
