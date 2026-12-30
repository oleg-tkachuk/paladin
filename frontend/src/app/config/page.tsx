"use client";

import { DENSE_LINK_TARGET } from "@/lib/ui/links";
import { PAGE_NAME } from "@/lib/navigation/sections";
import { useEffect, useMemo, useState, useSyncExternalStore } from "react";
import {
  ChevronDownIcon,
  ChevronUpIcon,
  ExclamationTriangleIcon,
  LockClosedIcon,
} from "@heroicons/react/24/outline";

import { RefreshButton } from "@/components/ui/RefreshButton";
import { PageHeader } from "@/components/layout/PageHeader";
import { CopyTextButton } from "@/components/ui/CopyTextButton";
import { ListLoadError } from "@/components/ui/ListLoadError";
import { StaleNotice } from "@/components/ui/StaleNotice";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { Button } from "@/components/ui/button";
import { Segmented } from "@/components/ui/Segmented";
import { Card } from "@/components/ui/Card";
import { Badge } from "@/components/ui/badge";
import { Skeleton } from "@/components/ui/Skeleton";
import { Select } from "@/components/ui/Select";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { Label } from "@/components/ui/label";
import { DiffView } from "@/components/ui/DiffView";
import { TableToolbar } from "@/components/ui/TableToolbar";
import { useConfig } from "@/hooks/useConfig";
import { useTableQuery } from "@/hooks/useTableUrl";
import {
  flagParam,
  textParam,
  useUrlState,
  type UrlCodec,
} from "@/hooks/useUrlState";
import { errorMessage } from "@/hooks/errorContract";
import { CONFIG_REFERENCE, CONFIG_SECTION_ABOUT } from "@/lib/configSections";
import { PAGE_TABLE } from "@/lib/table/urlState";
import {
  CONFIG_COLUMNS,
  configRows,
  NOT_SET_LABEL,
  REDACTED_LABEL,
  changeText,
  comparableConfigs,
  configChanges,
  filterChanges,
  filterConfigSections,
  onlyPaths,
  parseConfigSections,
  redactedCount,
  searchPieces,
  settingPath,
  withoutUnset,
  type ConfigChange,
  type ConfigSection,
  type ConfigValue,
} from "@/lib/configView";
import { exportColumns } from "@/lib/table/columns";
import { csvExport } from "@/lib/table/csv";
import { T } from "@/lib/ui/typography";
import { cn } from "@/lib/utils";
import { FROSTED_MUTED, STICKY_BELOW_TOPBAR } from "@/lib/ui/states";

// /config — the running control plane's configuration, as
// admin/v1.SystemService.GetConfig returns it: the loaded config.yaml with
// every secret redacted by the server. Read as sections — one per top-level
// key, each setting a dotted path and its value — with a search over names
// and values; the YAML stays one toggle away for copying, and Compare sets
// it beside the defaults — what this deployment changed — or a config.yaml
// pasted in, such as the one checked in.

type View = "sections" | "yaml" | "compare";
const VIEWS: { value: View; label: string }[] = [
  { value: "sections", label: "Sections" },
  { value: "yaml", label: "YAML" },
  { value: "compare", label: "Compare" },
];

/**
 * The section picker's "every section". Not a key a config section can have:
 * the YAML top level is the config schema's, and none starts with "__".
 */
const ALL_SECTIONS = "__all__";

// The view lives in the address, so it can be sent to somebody else.
const VIEW_PARAM: UrlCodec<View> = {
  read: (params) =>
    VIEWS.find((v) => v.value === params.get("view"))?.value ?? "sections",
  write: (view) => ({ view: view === "sections" ? null : view }),
};
const SECTION_PARAM = textParam("section");
const UNSET_PARAM = flagParam("unset");
const CHANGED_PARAM = flagParam("changed");

/** The list an export of the settings is named after. */
const CONFIG_LIST = "config";

const plural = (n: number, one: string, many: string) =>
  `${n} ${n === 1 ? one : many}`;

export default function ConfigPage() {
  const { config, defaults, path, loading, error, refresh } = useConfig();
  const [query, setQuery] = useTableQuery(PAGE_TABLE);
  const [view, setView] = useUrlState<View>(VIEW_PARAM, "sections");
  const [named, setNamed] = useUrlState(SECTION_PARAM, "");
  const [showUnset, setShowUnset] = useUrlState(UNSET_PARAM, false);
  const [changedOnly, setChangedOnly] = useUrlState(CHANGED_PARAM, false);
  const target = useHash();

  // A document that is not YAML is shown as text, not as nothing.
  const parsed = useMemo(() => {
    try {
      return { sections: parseConfigSections(config ?? ""), invalid: false };
    } catch {
      return { sections: [] as ConfigSection[], invalid: true };
    }
  }, [config]);
  // What this deployment set, by path. Null when the server sent no defaults
  // to tell it by.
  const changes = useMemo(() => {
    if (!defaults || parsed.invalid) return null;
    try {
      return new Map(
        configChanges(config ?? "", defaults).map((c) => [c.path, c]),
      );
    } catch {
      return null;
    }
  }, [config, defaults, parsed.invalid]);
  // A link may name a section this deployment does not have.
  const section = parsed.sections.some((s) => s.key === named)
    ? named
    : ALL_SECTIONS;
  const matched = useMemo(() => {
    const picked =
      section === ALL_SECTIONS
        ? parsed.sections
        : parsed.sections.filter((s) => s.key === section);
    const found = filterConfigSections(picked, query);
    return changedOnly && changes ? onlyPaths(found, changes) : found;
  }, [parsed.sections, section, query, changedOnly, changes]);
  const shown = useMemo(
    () => (showUnset ? matched : withoutUnset(matched)),
    [matched, showUnset],
  );
  const sectionOptions = useMemo(
    () => [
      { value: ALL_SECTIONS, label: "All sections" },
      ...parsed.sections.map((s) => ({
        value: s.key,
        label: `${s.key} (${s.entries.length})`,
      })),
    ],
    [parsed.sections],
  );
  const total = parsed.sections.reduce((n, s) => n + s.entries.length, 0);
  const matching = shown.reduce((n, s) => n + s.entries.length, 0);
  const secrets = redactedCount(parsed.sections);
  const effectiveView: View = parsed.invalid ? "yaml" : view;

  // The setting a link names is there only once the configuration is.
  const loaded = config !== null;
  useEffect(() => {
    if (!loaded || !target) return;
    document.getElementById(target)?.scrollIntoView({ block: "center" });
  }, [loaded, target]);

  return (
    <div className="space-y-6">
      <PageHeader
        title={PAGE_NAME.config}
        description="The control plane's running configuration, as loaded at boot. Secrets are redacted by the server; nothing here is editable."
        showDefaultActions={false}
        actions={
          <>
            <RefreshButton onClick={() => void refresh()} busy={loading} />
            <CopyTextButton
              variant="outline"
              text={config ?? ""}
              label="Copy all"
              disabled={!config}
            />
          </>
        }
      />

      {error && config !== null ? (
        <StaleNotice
          since={null}
          error={error}
          onRetry={() => void refresh()}
        />
      ) : null}

      {error && config === null ? (
        <Card className="p-8">
          <ListLoadError
            what="The configuration"
            reason={errorMessage(error)}
            error={error}
            onRetry={() => void refresh()}
          />
          {/^permission/i.test(error.message) ? (
            <p className={cn(T.hint, "text-center")}>
              It is shown to the{" "}
              <code className="font-mono">platform.admin</code> role only.
            </p>
          ) : null}
        </Card>
      ) : loading && !config ? (
        <div className="space-y-3">
          <Skeleton className="h-10 w-full" />
          <Skeleton className="h-64 w-full" />
        </div>
      ) : (
        <>
          <p
            className={cn(
              T.hint,
              "flex flex-wrap items-center gap-x-2 gap-y-1",
            )}
          >
            <span className={T.codeSmall}>{path || "source unknown"}</span>
            <span aria-hidden>·</span>
            <span>
              {plural(parsed.sections.length, "section", "sections")},{" "}
              {plural(total, "setting", "settings")}
            </span>
            {secrets > 0 ? (
              <>
                <span aria-hidden>·</span>
                <span className="inline-flex items-center gap-1">
                  <LockClosedIcon className="size-3.5" />
                  {plural(secrets, "secret", "secrets")} redacted
                </span>
              </>
            ) : null}
            <span aria-hidden>·</span>
            <a
              href={CONFIG_REFERENCE}
              target="_blank"
              rel="noreferrer"
              className="text-primary hover:underline"
            >
              Configuration reference
            </a>
          </p>

          <TableToolbar
            query={query}
            onQueryChange={setQuery}
            searchLabel="Search the configuration"
            placeholder="Search by setting or value…"
            filter={
              parsed.invalid
                ? undefined
                : {
                    label: "View",
                    options: VIEWS,
                    value: view,
                    onChange: setView,
                  }
            }
            count={
              effectiveView === "sections"
                ? { shown: matching, total }
                : undefined
            }
            csv={
              effectiveView === "sections"
                ? csvExport(
                    CONFIG_LIST,
                    exportColumns(CONFIG_COLUMNS),
                    configRows(shown),
                  )
                : undefined
            }
          >
            {effectiveView === "sections" ? (
              <>
                <Select
                  aria-label="Section"
                  value={section}
                  onChange={(key) => setNamed(key === ALL_SECTIONS ? "" : key)}
                  options={sectionOptions}
                  className="w-48"
                />
                {changes ? (
                  <ToolbarSwitch
                    label="Changed only"
                    checked={changedOnly}
                    onChange={setChangedOnly}
                  />
                ) : null}
                <ToolbarSwitch
                  label="Show unset"
                  checked={showUnset}
                  onChange={setShowUnset}
                />
              </>
            ) : null}
          </TableToolbar>

          {parsed.invalid ? (
            <p className="flex items-center gap-2 text-sm text-warning">
              <ExclamationTriangleIcon className="size-4" />
              The server sent something that is not YAML; it is shown as it
              came.
            </p>
          ) : null}

          {effectiveView === "compare" ? (
            <CompareView
              running={config ?? ""}
              defaults={defaults}
              query={query}
            />
          ) : effectiveView === "yaml" ? (
            <YamlView key={query} text={config ?? ""} query={query} />
          ) : shown.length === 0 ? (
            <NothingShown
              reason={
                parsed.sections.length === 0
                  ? "empty"
                  : matched.length > 0
                    ? "unset"
                    : query
                      ? "search"
                      : "unchanged"
              }
              onShowUnset={() => setShowUnset(true)}
              onShowAll={() => {
                setQuery("");
                setChangedOnly(false);
              }}
            />
          ) : (
            <Card className="gap-0 p-0">
              {shown.map((s) => (
                <SectionRows
                  key={s.key}
                  section={s}
                  changes={changes}
                  target={target}
                />
              ))}
            </Card>
          )}
        </>
      )}
    </div>
  );
}

/** What a hash names; one that is not well encoded names nothing. */
function hashTarget(hash: string): string {
  try {
    return decodeURIComponent(hash.slice(1));
  } catch {
    return "";
  }
}

/** The setting the address points at, "auth.jwt.issuer"; "" for none. */
function useHash(): string {
  return useSyncExternalStore(
    (changed) => {
      window.addEventListener("hashchange", changed);
      return () => window.removeEventListener("hashchange", changed);
    },
    () => hashTarget(window.location.hash),
    () => "",
  );
}

function ToolbarSwitch({
  label,
  checked,
  onChange,
}: {
  label: string;
  checked: boolean;
  onChange: (on: boolean) => void;
}) {
  return (
    <label className={cn(T.hint, "flex items-center gap-2")}>
      <Switch checked={checked} onCheckedChange={onChange} aria-label={label} />
      {label}
    </label>
  );
}

const NOTHING_SHOWN = {
  empty: "The configuration is empty.",
  unset: "Every setting that would show here is unset.",
  search: "No setting matches this search.",
  unchanged: "Every setting here has its default.",
} as const;

/** Why no setting is listed, and the way to the ones left out. */
function NothingShown({
  reason,
  onShowUnset,
  onShowAll,
}: {
  reason: keyof typeof NOTHING_SHOWN;
  onShowUnset: () => void;
  onShowAll: () => void;
}) {
  return (
    <Card className="items-center gap-3 p-8 text-center text-sm text-muted-foreground">
      <p>{NOTHING_SHOWN[reason]}</p>
      {reason === "unset" ? (
        <Button size="sm" variant="outline" onClick={onShowUnset}>
          Show unset
        </Button>
      ) : reason !== "empty" ? (
        <Button size="sm" variant="outline" onClick={onShowAll}>
          Clear filters
        </Button>
      ) : null}
    </Card>
  );
}

/** Scrolls to one match of the search in the YAML. */
function show(match: number, block: ScrollLogicalPosition) {
  document.querySelector(`[data-match="${match}"]`)?.scrollIntoView({ block });
}

/**
 * The document as the server sent it, each match of the search marked, and
 * the way from one to the next.
 */
function YamlView({ text, query }: { text: string; query: string }) {
  const pieces = useMemo(() => searchPieces(text, query), [text, query]);
  const matches = pieces.filter((p) => p.match !== null).length;
  const [at, setAt] = useState(0);
  // The first match, as far as it takes to see it and no further.
  useEffect(() => show(0, "nearest"), [pieces]);
  const step = (by: number) => {
    const next = (at + by + matches) % matches;
    setAt(next);
    show(next, "center");
  };
  return (
    <Card className="gap-0 p-0">
      {query.trim() ? (
        <div className="flex items-center gap-2 border-b px-4 py-2">
          <span className={T.hint} role="status">
            {matches === 0
              ? "No match in the YAML. Sections also searches full paths."
              : `Match ${at + 1} of ${matches}`}
          </span>
          {matches > 0 ? (
            <>
              <Button
                variant="outline"
                size="icon-xs"
                aria-label="Previous match"
                onClick={() => step(-1)}
              >
                <ChevronUpIcon className="size-4" />
              </Button>
              <Button
                variant="outline"
                size="icon-xs"
                aria-label="Next match"
                onClick={() => step(1)}
              >
                <ChevronDownIcon className="size-4" />
              </Button>
            </>
          ) : null}
        </div>
      ) : null}
      <pre className="paladin-scroll max-h-[70vh] overflow-auto px-6 py-5 font-mono text-xs leading-relaxed">
        {pieces.map((p, i) =>
          p.match === null ? (
            p.text
          ) : (
            <mark
              key={i}
              data-match={p.match}
              aria-current={p.match === at || undefined}
              className={cn(
                "rounded-sm bg-warning/30 text-foreground",
                p.match === at && "outline-2 outline-warning",
              )}
            >
              {p.text}
            </mark>
          ),
        )}
      </pre>
    </Card>
  );
}

/** What the running configuration is compared with. */
type CompareSource = "defaults" | "pasted";
type CompareForm = "table" | "yaml";

/**
 * The running configuration beside the defaults — what this deployment
 * changed — or beside one pasted in: a setting to a row, under its full path,
 * or the YAML line by line. Both sides are written out alike first
 * (comparableConfigs), so neither holds comments or key order as changes.
 * Nothing pasted is sent anywhere.
 */
function CompareView({
  running,
  defaults,
  query,
}: {
  running: string;
  defaults: string | null;
  query: string;
}) {
  const [form, setForm] = useState<CompareForm>("table");
  const [source, setSource] = useState<CompareSource>(
    defaults ? "defaults" : "pasted",
  );
  const [pasted, setPasted] = useState("");
  const other = source === "defaults" ? (defaults ?? "") : pasted;
  const compared = useMemo(() => {
    if (!other.trim()) return null;
    try {
      return {
        ...comparableConfigs(running, other),
        changes: configChanges(running, other),
      };
    } catch {
      return "invalid" as const;
    }
  }, [running, other]);
  const otherLabel = source === "defaults" ? "Defaults" : "Pasted";
  return (
    <Card className="space-y-3 p-4">
      <Segmented
        label="Compare against"
        options={[
          { value: "defaults", label: "Defaults", disabled: !defaults },
          { value: "pasted", label: "A pasted config.yaml" },
        ]}
        value={source}
        onChange={setSource}
      />
      {source === "defaults" ? (
        <p className={T.hint}>
          What this deployment changed: every setting the schema defaults,
          beside the value running. A setting with no default shows as set.
        </p>
      ) : (
        <div className="space-y-1.5">
          <Label htmlFor="config-compare">Compare with</Label>
          <Textarea
            id="config-compare"
            value={pasted}
            onChange={(e) => setPasted(e.target.value)}
            placeholder="Paste a config.yaml, such as the one checked in"
            className="min-h-32 font-mono text-xs"
            spellCheck={false}
          />
          <p className={T.hint}>
            Comments, quoting and key order are not counted, and a secret the
            server redacts is redacted in the pasted copy too.
          </p>
        </div>
      )}
      {compared === "invalid" ? (
        <p className="flex items-center gap-2 text-sm text-warning">
          <ExclamationTriangleIcon className="size-4" />
          The pasted text is not YAML.
        </p>
      ) : compared ? (
        <>
          <Segmented
            label="Show changes as"
            options={[
              { value: "table", label: "Settings" },
              { value: "yaml", label: "YAML diff" },
            ]}
            value={form}
            onChange={setForm}
          />
          {form === "table" ? (
            <ChangesTable
              changes={compared.changes}
              query={query}
              otherLabel={otherLabel}
            />
          ) : (
            <>
              {query.trim() ? (
                <p className={T.hint}>
                  The search narrows Settings; the YAML diff shows every change.
                </p>
              ) : null}
              <DiffView
                before={compared.other}
                after={compared.running}
                beforeLabel={otherLabel}
                afterLabel="Running"
              />
            </>
          )}
        </>
      ) : null}
    </Card>
  );
}

function ChangesTable({
  changes,
  query,
  otherLabel,
}: {
  changes: readonly ConfigChange[];
  query: string;
  otherLabel: string;
}) {
  const shown = filterChanges(changes, query);
  if (changes.length === 0) {
    return <p className={T.hint}>No setting differs.</p>;
  }
  return (
    <>
      <p className={T.hint} role="status">
        {shown.length === changes.length
          ? `${plural(changes.length, "setting differs", "settings differ")}`
          : `${shown.length} of ${plural(changes.length, "setting that differs", "settings that differ")}`}
      </p>
      {shown.length > 0 ? (
        <Table aria-label={`Settings that differ, ${otherLabel} and Running`}>
          <TableHeader>
            <TableRow>
              <TableHead>Setting</TableHead>
              <TableHead>{otherLabel}</TableHead>
              <TableHead>Running</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {shown.map((c) => (
              <TableRow key={c.path} className="align-top">
                <TableCell className={cn(T.codeSmall, WRAPPED)}>
                  {c.path}
                </TableCell>
                <TableCell className={WRAPPED}>
                  <ValueView value={c.other ?? UNSET} />
                </TableCell>
                <TableCell className={WRAPPED}>
                  <ValueView value={c.running ?? UNSET} />
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      ) : (
        <p className={T.hint}>No setting that differs matches this search.</p>
      )}
    </>
  );
}

const UNSET: ConfigValue = { kind: "empty" };
/** Long paths and values wrap: cut short, two of them read alike. */
const WRAPPED = "whitespace-normal break-all";

function SectionRows({
  section,
  changes,
  target,
}: {
  section: ConfigSection;
  /** What differs from the defaults, by path; null when it is not known. */
  changes: ReadonlyMap<string, ConfigChange> | null;
  /** The setting the address points at. */
  target: string;
}) {
  const titleId = `config-${section.key}-title`;
  return (
    <section aria-labelledby={titleId} className="border-b last:border-b-0">
      <div
        className={cn(
          STICKY_BELOW_TOPBAR,
          FROSTED_MUTED,
          "flex items-center justify-between gap-3 border-b px-4 py-2",
        )}
      >
        <div className="min-w-0">
          <h2 id={titleId} className="font-mono text-sm font-semibold">
            {section.key}
            <span className="ml-2 font-sans text-xs font-normal text-muted-foreground">
              {section.entries.length}
            </span>
          </h2>
          {CONFIG_SECTION_ABOUT[section.key] ? (
            <p className={T.hint}>{CONFIG_SECTION_ABOUT[section.key]}</p>
          ) : null}
        </div>
        <CopyTextButton
          variant="ghost"
          size="xs"
          text={section.yaml}
          label="Copy"
          name={`Copy section ${section.key}`}
        />
      </div>
      <dl>
        {section.entries.map((e) => {
          const path = settingPath({ section: section.key, entry: e });
          const change = changes?.get(path);
          return (
            <div
              key={path}
              id={path}
              className={cn(
                "grid gap-1 px-4 py-1.5 hover:bg-muted/30 sm:grid-cols-[minmax(12rem,20rem)_1fr] sm:gap-6",
                path === target && "bg-primary/10",
              )}
            >
              <dt className={cn(T.codeSmall, "break-all")}>
                {/* Its own address, to send to somebody else. */}
                <a
                  href={`#${encodeURIComponent(path)}`}
                  title={`Link to ${path}`}
                  className={cn(
                    DENSE_LINK_TARGET,
                    "text-muted-foreground hover:text-foreground hover:underline",
                  )}
                >
                  {e.path || section.key}
                </a>
              </dt>
              <dd className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1">
                <ValueView value={e.value} />
                {change ? (
                  <span className={cn(T.hint, "break-all")}>
                    <Badge variant="outline" className="mr-1.5 font-normal">
                      changed
                    </Badge>
                    default: {changeText(change.other)}
                  </span>
                ) : null}
              </dd>
            </div>
          );
        })}
      </dl>
    </section>
  );
}

function ValueView({ value }: { value: ConfigValue }) {
  switch (value.kind) {
    case "redacted":
      return (
        <Badge variant="outline" className="gap-1 font-normal">
          <LockClosedIcon className="size-3" />
          {REDACTED_LABEL}
        </Badge>
      );
    case "empty":
      return <span className={cn(T.hint, "italic")}>{NOT_SET_LABEL}</span>;
    case "bool":
      return (
        <span
          className={cn(
            T.codeSmall,
            value.value ? "text-success" : "text-muted-foreground",
          )}
        >
          {String(value.value)}
        </span>
      );
    case "list":
      return (
        <span className="flex flex-wrap gap-1">
          {value.items.map((item, i) => (
            <code
              key={`${i}-${item}`}
              className="rounded bg-muted px-1.5 py-0.5 font-mono text-xs break-all"
            >
              {item}
            </code>
          ))}
        </span>
      );
    case "number":
      return (
        <span className={cn(T.codeSmall, "tabular-nums")}>{value.text}</span>
      );
    case "text":
      return <span className={cn(T.codeSmall, "break-all")}>{value.text}</span>;
  }
}
