"use client";

import { exportColumns, type TableColumns } from "@/lib/table/columns";
import { csvExport } from "@/lib/table/csv";
import { useMemo, useState } from "react";

import { Badge } from "@/components/ui/badge";
import { Card } from "@/components/ui/Card";
import { SortableHead, StaticHead } from "@/components/ui/SortHeader";
import { TableToolbar } from "@/components/ui/TableToolbar";
import {
  SelectContent,
  SelectItem,
  SelectRoot,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/Select";
import {
  Table,
  TableBody,
  TableCell,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import type {
  MCPInspectResponse,
  MCPProfile,
  MCPTool,
} from "@/gen/paladin/admin/v1/mcp_inspect_service_pb";
import { DetailPanel } from "@/components/ui/DetailPanel";
import {
  RecordField,
  RecordFields,
  openableRow,
} from "@/components/ui/RecordDialog";
import { useDetailPanel } from "@/hooks/useDetailPanel";
import { useTableView } from "@/hooks/useTableView";
import {
  isPattern,
  matchingEntry,
  patternMatches,
  patternPrefix,
} from "@/lib/mcpPattern";
import type { TableUrl } from "@/lib/table/urlState";
import type { SortAccessors } from "@/lib/table/view";
import { T } from "@/lib/ui/typography";
import { cn } from "@/lib/utils";

import { MCP_PLANES, planeTone } from "./mcp-status";

// Each table on the tools page keeps its view and its open record in the URL
// under its own names: the catalog and the always-deny list both open tools,
// and an id one of them holds must not open the other's panel.
export const TOOLS_TABLE: TableUrl = { namespace: "tools" };
export const PROFILES_TABLE: TableUrl = { namespace: "profiles" };
export const DENIED_TABLE: TableUrl = { namespace: "denied" };

const ALL = "__all__";

// The columns of the tools table; the empty row spans them.
const TOOL_COLUMNS = 5;

// How much a call can change, for sorting by effect: reads first.
const EFFECT_RANK = { read: 0, mutates: 1, destructive: 2 } as const;

type ToolColumn = "tool" | "plane" | "effect" | "op";
const TOOL_SORT: SortAccessors<MCPTool, ToolColumn> = {
  tool: (t) => t.name,
  plane: (t) => t.audience,
  effect: (t) =>
    t.destructive
      ? EFFECT_RANK.destructive
      : t.mutates
        ? EFFECT_RANK.mutates
        : EFFECT_RANK.read,
  op: (t) => t.capabilityOp || undefined,
};
const TOOL_SEARCH = (t: MCPTool) => [t.name, t.description, t.capabilityOp];

/** What a call does: reads, changes state, or may destroy something — and
 * whether it reaches past Paladin. The server sends the same as MCP hints. */
export function EffectBadge({
  tool,
}: {
  tool: Pick<MCPTool, "mutates" | "destructive" | "openWorld">;
}) {
  return (
    <span className="inline-flex flex-wrap gap-1">
      {tool.destructive ? (
        <Badge variant="destructive">{EFFECT_WORDS.destructive}</Badge>
      ) : tool.mutates ? (
        <Badge variant="warning">{EFFECT_WORDS.mutates}</Badge>
      ) : (
        <Badge variant="outline">{EFFECT_WORDS.read}</Badge>
      )}
      {tool.openWorld ? (
        <Badge variant="info">{EFFECT_WORDS.openWorld}</Badge>
      ) : null}
    </span>
  );
}

/** The words of a tool's effect badges. */
const EFFECT_WORDS = {
  destructive: "destructive",
  mutates: "changes state",
  read: "read",
  openWorld: "open world",
} as const;

/** A tool's effect as its badges say it, in words. */
function effectText(t: MCPTool): string {
  const effect = t.destructive
    ? EFFECT_WORDS.destructive
    : t.mutates
      ? EFFECT_WORDS.mutates
      : EFFECT_WORDS.read;
  return t.openWorld ? `${effect}, ${EFFECT_WORDS.openWorld}` : effect;
}

/** The badge of a tool the server always denies. */
const ALWAYS_DENIED = "always denied";
/** Stands for a value a tool does not have. */
const NONE = "—";
/** The tools list's name, as an export names its file. */
const TOOLS_LIST = "mcp-tools";

/**
 * The tools table's columns: the header it shows and the text an export
 * writes. Whether a tool is always denied depends on the server's list.
 */
function toolColumns(
  inspect: MCPInspectResponse,
): TableColumns<MCPTool, ToolColumn | "description"> {
  return {
    tool: {
      header: "Tool",
      text: (t) =>
        matchingEntry(inspect.alwaysDeny, t.name)
          ? `${t.name} (${ALWAYS_DENIED})`
          : t.name,
    },
    plane: { header: "Plane", text: (t) => t.audience },
    effect: { header: "Effect", text: effectText },
    op: { header: "Capability op", text: (t) => t.capabilityOp || NONE },
    description: { header: "Description", text: (t) => t.description },
  };
}

// How many of a profile's patterns its row shows before "+N more".
const PATTERNS_SHOWN = 4;

/** Each tool's record: everything the row shows and what it cuts. */
export function ToolPanel({
  tool,
  inspect,
  onClose,
}: {
  tool: MCPTool | null;
  inspect: MCPInspectResponse;
  onClose: () => void;
}) {
  const profiles = tool
    ? inspect.profiles.filter((p) => p.tools.includes(tool.name))
    : [];
  const deniedBy = tool
    ? matchingEntry(inspect.alwaysDeny, tool.name)
    : undefined;
  return (
    <DetailPanel
      open={tool !== null}
      onClose={onClose}
      rowId={tool?.name}
      title="Tool"
      identifier={tool?.name}
    >
      {tool ? (
        <RecordFields>
          <RecordField label="Plane">
            <Badge variant={planeTone(tool.audience)}>{tool.audience}</Badge>
          </RecordField>
          <RecordField label="Effect">
            <EffectBadge tool={tool} />
          </RecordField>
          <RecordField label="Description">
            {tool.description || "—"}
          </RecordField>
          <RecordField label="Capability op" mono>
            {tool.capabilityOp || "— (a JWT is enough)"}
          </RecordField>
          <RecordField label="Offered by">
            {deniedBy ? (
              <span className="inline-flex flex-wrap items-center gap-1">
                <Badge variant="destructive">always denied</Badge>
                {deniedBy !== tool.name ? (
                  <span className="text-muted-foreground">
                    by <span className={T.code}>{deniedBy}</span>
                  </span>
                ) : null}
              </span>
            ) : profiles.length === 0 ? (
              <span className="text-muted-foreground">no profile</span>
            ) : (
              <span className="inline-flex flex-wrap gap-1">
                {profiles.map((p) => (
                  <Badge key={p.name} variant="outline" className={T.code}>
                    {p.name}
                  </Badge>
                ))}
              </span>
            )}
          </RecordField>
        </RecordFields>
      ) : null}
    </DetailPanel>
  );
}

/** A deny pattern's record: every registered tool it keeps from agents. */
function DenyPatternPanel({
  pattern,
  inspect,
  onClose,
}: {
  pattern: string | null;
  inspect: MCPInspectResponse;
  onClose: () => void;
}) {
  const matched = pattern
    ? inspect.toolCatalog.filter((t) => patternMatches(pattern, t.name))
    : [];
  return (
    <DetailPanel
      open={pattern !== null}
      onClose={onClose}
      rowId={pattern ?? undefined}
      title="Deny pattern"
      identifier={pattern ?? undefined}
    >
      {pattern ? (
        <RecordFields>
          <RecordField label="Matches">
            {patternPrefix(pattern) ? (
              <>
                Every tool whose name starts with{" "}
                <span className={T.code}>{patternPrefix(pattern)}</span>
              </>
            ) : (
              "Every tool"
            )}
            , in every profile, admin included.
          </RecordField>
          <RecordField
            label={`Tools (${matched.length} of ${inspect.toolCatalog.length})`}
          >
            {matched.length === 0 ? (
              <span className="text-muted-foreground">
                No registered tool matches: the pattern keeps out tools a later
                release may add.
              </span>
            ) : (
              <ul className="flex flex-col gap-2">
                {matched.map((t) => (
                  <li key={t.name} className="flex flex-col gap-1">
                    <span className="inline-flex flex-wrap items-center gap-1">
                      <span className={cn(T.code, "break-all")}>{t.name}</span>
                      <Badge variant={planeTone(t.audience)}>
                        {t.audience}
                      </Badge>
                      <EffectBadge tool={t} />
                    </span>
                    {t.description ? (
                      <span className="text-muted-foreground">
                        {t.description}
                      </span>
                    ) : null}
                  </li>
                ))}
              </ul>
            )}
          </RecordField>
        </RecordFields>
      ) : null}
    </DetailPanel>
  );
}

/** A profile's record: its patterns and denials whole, and what they leave. */
function ProfilePanel({
  profile,
  inspect,
  onClose,
}: {
  profile: MCPProfile | null;
  inspect: MCPInspectResponse;
  onClose: () => void;
}) {
  return (
    <DetailPanel
      open={profile !== null}
      onClose={onClose}
      rowId={profile?.name}
      title="Profile"
      identifier={profile?.name}
    >
      {profile ? (
        <RecordFields>
          <RecordField label="Source">
            <Badge variant="outline">{profile.source.replace("_", " ")}</Badge>
          </RecordField>
          <RecordField label="Allows">
            <PatternList patterns={profile.rawPatterns} />
          </RecordField>
          <RecordField label="Also denies">
            {profile.deny.length ? (
              <PatternList patterns={profile.deny} variant="destructive" />
            ) : (
              "—"
            )}
          </RecordField>
          <RecordField
            label={`Tools (${profile.tools.length} of ${inspect.toolCatalog.length})`}
          >
            <PatternList patterns={profile.tools} />
          </RecordField>
        </RecordFields>
      ) : null}
    </DetailPanel>
  );
}

function PatternList({
  patterns,
  variant = "outline",
}: {
  patterns: readonly string[];
  variant?: "outline" | "destructive";
}) {
  return (
    <span className="inline-flex flex-wrap gap-1">
      {patterns.map((p) => (
        <Badge key={p} variant={variant} className={T.code}>
          {p}
        </Badge>
      ))}
    </span>
  );
}

/**
 * Every tool the server registers, and which profile exposes it. Filters
 * answer the two questions this list is opened for: what can an agent on
 * profile X do, and what touches the data plane.
 */
export function MCPTools({ inspect }: { inspect: MCPInspectResponse }) {
  const [plane, setPlane] = useState<string>(ALL);
  const [profile, setProfile] = useState<string>(
    inspect.transports?.http?.profile || ALL,
  );
  const inProfile = useMemo(() => {
    const p = inspect.profiles.find((x) => x.name === profile);
    return p ? new Set(p.tools) : null;
  }, [inspect.profiles, profile]);
  // Looked up in the whole catalog, so a link opens a tool the filters hide.
  const detail = useDetailPanel(undefined, TOOLS_TABLE);
  const opened =
    inspect.toolCatalog.find((t) => t.name === detail.openId) ?? null;

  const narrowed = inspect.toolCatalog.filter(
    (t: MCPTool) =>
      (plane === ALL || t.audience === plane) &&
      (!inProfile || inProfile.has(t.name)),
  );
  const view = useTableView(narrowed, {
    text: TOOL_SEARCH,
    accessors: TOOL_SORT,
    url: TOOLS_TABLE,
  });
  const rows = view.rows;
  const sortProps = { current: view.sort, onSort: view.toggleSort };
  const columns = toolColumns(inspect);

  return (
    <div className="space-y-3">
      <TableToolbar
        query={view.query}
        onQueryChange={view.setQuery}
        searchLabel="Search tools"
        placeholder="Search by name or description…"
        count={{ shown: rows.length, total: inspect.toolCatalog.length }}
        csv={csvExport(TOOLS_LIST, exportColumns(columns), rows)}
      >
        <SelectRoot value={plane} onValueChange={setPlane}>
          <SelectTrigger aria-label="Plane" className="w-[150px]">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value={ALL}>All planes</SelectItem>
            {MCP_PLANES.map((p) => (
              <SelectItem key={p} value={p}>
                {p} plane
              </SelectItem>
            ))}
          </SelectContent>
        </SelectRoot>
        <SelectRoot value={profile} onValueChange={setProfile}>
          <SelectTrigger aria-label="Profile" className="w-50">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value={ALL}>Every registered tool</SelectItem>
            {inspect.profiles.map((p) => (
              <SelectItem key={p.name} value={p.name}>
                Profile {p.name}
              </SelectItem>
            ))}
          </SelectContent>
        </SelectRoot>
      </TableToolbar>
      <Card className="p-0">
        <Table>
          <TableHeader>
            <TableRow>
              <SortableHead
                label={columns.tool.header}
                column="tool"
                {...sortProps}
              />
              <SortableHead
                label={columns.plane.header}
                column="plane"
                {...sortProps}
              />
              <SortableHead
                label={columns.effect.header}
                column="effect"
                {...sortProps}
              />
              <SortableHead
                label={columns.op.header}
                column="op"
                className="hidden @md:table-cell"
                {...sortProps}
              />
              <StaticHead className="hidden @2xl:table-cell">
                {columns.description.header}
              </StaticHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {rows.length === 0 ? (
              <TableRow>
                <TableCell
                  colSpan={TOOL_COLUMNS}
                  className="py-8 text-center text-xs text-muted-foreground"
                >
                  No tool matches.
                </TableCell>
              </TableRow>
            ) : (
              rows.map((t) => (
                <TableRow
                  key={t.name}
                  {...openableRow(() => detail.open(t.name))}
                  {...detail.rowProps(t.name)}
                >
                  <TableCell className={T.code}>
                    {t.name}
                    {matchingEntry(inspect.alwaysDeny, t.name) ? (
                      <Badge variant="destructive" className="ml-2">
                        {ALWAYS_DENIED}
                      </Badge>
                    ) : null}
                  </TableCell>
                  <TableCell>
                    <Badge variant={planeTone(t.audience)}>{t.audience}</Badge>
                  </TableCell>
                  <TableCell>
                    <EffectBadge tool={t} />
                  </TableCell>
                  <TableCell
                    className={`hidden @md:table-cell ${T.code} text-muted-foreground`}
                  >
                    {t.capabilityOp || NONE}
                  </TableCell>
                  <TableCell className="hidden @2xl:table-cell whitespace-normal text-muted-foreground">
                    {t.description}
                  </TableCell>
                </TableRow>
              ))
            )}
          </TableBody>
        </Table>
      </Card>
      <ToolPanel tool={opened} inspect={inspect} onClose={detail.close} />
    </div>
  );
}

/** Each profile, where it comes from, and how many tools it leaves visible. */
export function MCPProfiles({ inspect }: { inspect: MCPInspectResponse }) {
  const inUse = new Set(
    [
      inspect.transports?.http?.profile,
      inspect.transports?.stdio?.profile,
    ].filter(Boolean),
  );
  const detail = useDetailPanel(undefined, PROFILES_TABLE);
  const opened = inspect.profiles.find((p) => p.name === detail.openId) ?? null;
  return (
    <Card className="p-0">
      <Table>
        <TableHeader>
          <TableRow>
            <StaticHead>Profile</StaticHead>
            <StaticHead>Source</StaticHead>
            <StaticHead className="hidden @md:table-cell">Allows</StaticHead>
            <StaticHead className="text-right">Tools visible</StaticHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {inspect.profiles.map((p) => (
            <TableRow
              key={p.name}
              {...openableRow(() => detail.open(p.name))}
              {...detail.rowProps(p.name)}
            >
              <TableCell>
                <span className={T.code}>{p.name}</span>
                {inUse.has(p.name) ? (
                  <Badge variant="success" className="ml-2">
                    in use
                  </Badge>
                ) : null}
              </TableCell>
              <TableCell>
                <Badge variant="outline">{p.source.replace("_", " ")}</Badge>
              </TableCell>
              <TableCell className="hidden @md:table-cell whitespace-normal">
                <span className="inline-flex flex-wrap items-center gap-1">
                  {p.rawPatterns.slice(0, PATTERNS_SHOWN).map((pat) => (
                    <Badge key={pat} variant="outline" className={T.code}>
                      {pat}
                    </Badge>
                  ))}
                  {p.rawPatterns.length > PATTERNS_SHOWN ? (
                    <span className="text-muted-foreground">
                      +{p.rawPatterns.length - PATTERNS_SHOWN} more
                    </span>
                  ) : null}
                  {p.deny.length ? (
                    <span className="text-muted-foreground">
                      · denies {p.deny.length}
                    </span>
                  ) : null}
                </span>
              </TableCell>
              <TableCell className="text-right tabular-nums">
                {p.tools.length}
                <span className="text-muted-foreground">
                  {" "}
                  / {inspect.toolCatalog.length}
                </span>
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
      <p className={`border-t px-4 py-3 ${T.hint}`}>
        Tools visible is after the always-deny list. Open a profile to see
        exactly which.
      </p>
      <ProfilePanel profile={opened} inspect={inspect} onClose={detail.close} />
    </Card>
  );
}

/** The global deny list, joined to the catalog. */
export function MCPAlwaysDeny({ inspect }: { inspect: MCPInspectResponse }) {
  const byName = new Map(inspect.toolCatalog.map((t) => [t.name, t]));
  const detail = useDetailPanel(undefined, DENIED_TABLE);
  const opened = (detail.openId && byName.get(detail.openId)) || null;
  // A pattern opens its own record; a literal name nobody registers has
  // nothing more to show than its row.
  const openedPattern =
    detail.openId &&
    !opened &&
    isPattern(detail.openId) &&
    inspect.alwaysDeny.includes(detail.openId)
      ? detail.openId
      : null;
  if (inspect.alwaysDeny.length === 0) {
    return (
      <Card className="p-8 text-center">
        <p className="text-sm text-warning">
          The always-deny list is empty: every profile can expose credential,
          user and policy tools. The built-in list applies only while{" "}
          <span className={T.code}>mcp.always_deny</span> is left unset.
        </p>
      </Card>
    );
  }
  return (
    <Card className="p-0">
      <Table>
        <TableHeader>
          <TableRow>
            <StaticHead>Denied</StaticHead>
            <StaticHead>Plane</StaticHead>
            <StaticHead className="hidden @2xl:table-cell">
              Why it matters
            </StaticHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {inspect.alwaysDeny.map((d) => {
            const t = byName.get(d);
            return (
              <TableRow
                key={d}
                {...(t || isPattern(d)
                  ? {
                      ...openableRow(() => detail.open(d)),
                      ...detail.rowProps(d),
                    }
                  : {})}
              >
                {/* A long name wraps, so the plane chip beside it keeps
                    its width on a phone instead of running off the card. */}
                <TableCell
                  className={cn(T.code, "whitespace-normal break-all")}
                >
                  {d}
                </TableCell>
                <TableCell>
                  {t ? (
                    <Badge variant={planeTone(t.audience)}>{t.audience}</Badge>
                  ) : (
                    <Badge variant="outline">
                      {isPattern(d) ? "pattern" : "not registered"}
                    </Badge>
                  )}
                </TableCell>
                <TableCell className="hidden @2xl:table-cell whitespace-normal text-muted-foreground">
                  {t?.description ??
                    (isPattern(d)
                      ? "Every tool whose name starts with this prefix."
                      : "No tool by this name is registered.")}
                </TableCell>
              </TableRow>
            );
          })}
        </TableBody>
      </Table>
      <p className={`border-t px-4 py-3 ${T.hint}`}>
        Applied after every profile, admin included: an agent never sees these
        tools.
      </p>
      <ToolPanel tool={opened} inspect={inspect} onClose={detail.close} />
      <DenyPatternPanel
        pattern={openedPattern}
        inspect={inspect}
        onClose={detail.close}
      />
    </Card>
  );
}
