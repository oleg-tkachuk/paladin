// The running control-plane configuration (SystemService.GetConfig), read as
// sections an operator can scan: one per top-level key, each a list of
// dotted paths and the value at each. The YAML is parsed with js-yaml, never
// split by hand.

import { dump, load } from "js-yaml";

import type { TableColumns } from "@/lib/table/columns";

/**
 * What the server writes in place of a secret (config.Redacted in
 * backend/internal/config/resolver.go; documented on GetConfigResponse.yaml).
 */
export const REDACTED = "***";

export type ConfigValue =
  | { kind: "text"; text: string }
  | { kind: "number"; text: string }
  | { kind: "bool"; value: boolean }
  | { kind: "empty" }
  | { kind: "redacted" }
  | { kind: "list"; items: string[] };

export interface ConfigEntry {
  /** The path below the section, "postgres.dsn"; "" for a scalar section. */
  path: string;
  value: ConfigValue;
}

export interface ConfigSection {
  key: string;
  entries: ConfigEntry[];
  /** The section as YAML, for copying it alone. */
  yaml: string;
}

const isMap = (v: unknown): v is Record<string, unknown> =>
  typeof v === "object" && v !== null && !Array.isArray(v);

const scalarText = (v: unknown): string =>
  typeof v === "string" ? v : JSON.stringify(v);

function valueOf(v: unknown): ConfigValue {
  if (v === REDACTED) return { kind: "redacted" };
  if (v === null || v === undefined || v === "") return { kind: "empty" };
  if (typeof v === "boolean") return { kind: "bool", value: v };
  if (typeof v === "number") return { kind: "number", text: String(v) };
  if (Array.isArray(v)) {
    return v.length === 0
      ? { kind: "empty" }
      : { kind: "list", items: v.map(scalarText) };
  }
  return { kind: "text", text: String(v) };
}

// Maps are walked into dotted paths; a list stays one entry, a map item as
// JSON, since list items have no names to path by.
function flatten(v: unknown, prefix: string, out: ConfigEntry[]) {
  if (isMap(v) && Object.keys(v).length > 0) {
    for (const [k, child] of Object.entries(v)) {
      flatten(child, prefix ? `${prefix}.${k}` : k, out);
    }
    return;
  }
  out.push({ path: prefix, value: isMap(v) ? { kind: "empty" } : valueOf(v) });
}

/**
 * The configuration's sections, in the order the server wrote them; none for
 * an empty document. A document that is not YAML throws, so the page can show
 * it as text rather than as nothing.
 */
export function parseConfigSections(yaml: string): ConfigSection[] {
  if (!yaml.trim()) return [];
  const doc = load(yaml);
  if (!isMap(doc)) return [];
  return Object.entries(doc).map(([key, v]) => {
    const entries: ConfigEntry[] = [];
    flatten(v, "", entries);
    return { key, entries, yaml: dump({ [key]: v }) };
  });
}

/** How an entry's value reads, for a search. */
function entryText(e: ConfigEntry): string {
  const v = e.value;
  switch (v.kind) {
    case "text":
    case "number":
      return v.text;
    case "bool":
      return String(v.value);
    case "list":
      return v.items.join(" ");
    case "redacted":
      return REDACTED;
    case "empty":
      return "";
  }
}

/**
 * The sections and entries a search matches, by section name, path or value,
 * case-insensitively. A section whose name matches keeps every entry; one
 * with no matching entry is left out.
 */
export function filterConfigSections(
  sections: ConfigSection[],
  query: string,
): ConfigSection[] {
  const q = query.trim().toLowerCase();
  if (!q) return sections;
  return sections.flatMap((s) => {
    if (s.key.toLowerCase().includes(q)) return [s];
    const entries = s.entries.filter(
      (e) =>
        `${s.key}.${e.path}`.toLowerCase().includes(q) ||
        entryText(e).toLowerCase().includes(q),
    );
    return entries.length > 0 ? [{ ...s, entries }] : [];
  });
}

/** How many entries hold a redacted secret. */
export function redactedCount(sections: ConfigSection[]): number {
  return sections.reduce(
    (n, s) => n + s.entries.filter((e) => e.value.kind === "redacted").length,
    0,
  );
}

/** The sections with their unset entries left out, and no section emptied. */
export function withoutUnset(sections: ConfigSection[]): ConfigSection[] {
  return sections.flatMap((s) => {
    const entries = s.entries.filter((e) => e.value.kind !== "empty");
    return entries.length > 0 ? [{ ...s, entries }] : [];
  });
}

/**
 * A copy of `other` with each value the running configuration redacts
 * redacted too, so a secret written out in a checked-in file does not read
 * as a difference the server would never show.
 */
function redactedAsIn(other: unknown, running: unknown): unknown {
  if (running === REDACTED) {
    return other === null || other === undefined || other === ""
      ? other
      : REDACTED;
  }
  if (isMap(other) && isMap(running)) {
    return Object.fromEntries(
      Object.entries(other).map(([k, v]) => [k, redactedAsIn(v, running[k])]),
    );
  }
  if (Array.isArray(other) && Array.isArray(running)) {
    return other.map((v, i) => redactedAsIn(v, running[i]));
  }
  return other;
}

/** A parsed document as YAML in one fixed form: keys sorted, lines unwrapped. */
const canonical = (doc: unknown): string =>
  doc === undefined || doc === null
    ? ""
    : dump(doc, { sortKeys: true, lineWidth: -1 });

/**
 * The running configuration and another one — a config.yaml as checked in —
 * written out alike for a line diff: both parsed and dumped again with their
 * keys sorted, so comments, quoting and key order do not count as changes,
 * and the other's secrets redacted where the server redacts them. A document
 * that is not YAML throws.
 */
export function comparableConfigs(
  running: string,
  other: string,
): { running: string; other: string } {
  // js-yaml refuses an empty document; here it is an empty configuration.
  const parse = (yaml: string) => (yaml.trim() ? load(yaml) : null);
  const runningDoc = parse(running);
  const otherDoc = parse(other);
  return {
    running: canonical(runningDoc),
    other: canonical(redactedAsIn(otherDoc, runningDoc)),
  };
}

/** What a redacted secret reads as, on the page and in an export. */
export const REDACTED_LABEL = "secret · redacted";

/** What a setting with no value reads as, on the page and in an export. */
export const NOT_SET_LABEL = "not set";

/** How an export joins a list's items in one cell. */
const LIST_SEPARATOR = "; ";

/** A value as one line of text, as the page shows it. */
export function configValueText(value: ConfigValue): string {
  switch (value.kind) {
    case "redacted":
      return REDACTED_LABEL;
    case "empty":
      return NOT_SET_LABEL;
    case "bool":
      return String(value.value);
    case "list":
      return value.items.join(LIST_SEPARATOR);
    case "number":
    case "text":
      return value.text;
  }
}

/** One setting of one section: a row of an export. */
export interface ConfigRow {
  section: string;
  entry: ConfigEntry;
}

/** Every setting of the sections, in their order, one row each. */
export function configRows(sections: readonly ConfigSection[]): ConfigRow[] {
  return sections.flatMap((s) =>
    s.entries.map((entry) => ({ section: s.key, entry })),
  );
}

/** The full dotted path of a setting; a scalar section's is its key. */
export function settingPath({ section, entry }: ConfigRow): string {
  return entry.path ? `${section}.${entry.path}` : section;
}

/** The columns an export of the sections writes. */
export const CONFIG_COLUMNS: TableColumns<
  ConfigRow,
  "section" | "setting" | "value"
> = {
  section: { header: "Section", text: (r) => r.section },
  setting: { header: "Setting", text: settingPath },
  value: { header: "Value", text: (r) => configValueText(r.entry.value) },
};

/** A setting that differs between two configurations; null where it is unset. */
export interface ConfigChange {
  /** The full dotted path. */
  path: string;
  other: ConfigValue | null;
  running: ConfigValue | null;
}

/** Every set value by its full path; an unset one is the same as an absent one. */
function setValues(yaml: string): Map<string, ConfigValue> {
  return new Map(
    configRows(withoutUnset(parseConfigSections(yaml))).map((r) => [
      settingPath(r),
      r.entry.value,
    ]),
  );
}

/**
 * The settings that differ between the running configuration and another, in
 * path order, compared as comparableConfigs writes them. A document that is
 * not YAML throws.
 */
export function configChanges(running: string, other: string): ConfigChange[] {
  const alike = comparableConfigs(running, other);
  const now = setValues(alike.running);
  const then = setValues(alike.other);
  return [...new Set([...now.keys(), ...then.keys()])]
    .sort()
    .map((path) => ({
      path,
      running: now.get(path) ?? null,
      other: then.get(path) ?? null,
    }))
    .filter((c) => JSON.stringify(c.running) !== JSON.stringify(c.other));
}

/** The changes a search matches, by path or by either value. */
export function filterChanges(
  changes: readonly ConfigChange[],
  query: string,
): ConfigChange[] {
  const q = query.trim().toLowerCase();
  return changes.filter((c) =>
    [c.path, changeText(c.other), changeText(c.running)].some((s) =>
      s.toLowerCase().includes(q),
    ),
  );
}

/** One side of a change as text. */
export function changeText(value: ConfigValue | null): string {
  return value ? configValueText(value) : NOT_SET_LABEL;
}

/** The sections with only the settings at `paths`, and no section emptied. */
export function onlyPaths(
  sections: readonly ConfigSection[],
  paths: ReadonlyMap<string, unknown>,
): ConfigSection[] {
  return sections.flatMap((s) => {
    const entries = s.entries.filter((entry) =>
      paths.has(settingPath({ section: s.key, entry })),
    );
    return entries.length > 0 ? [{ ...s, entries }] : [];
  });
}

/** A piece of text, and which match of the search it is; null for none. */
export interface TextPiece {
  text: string;
  match: number | null;
}

/** A text cut at each match of a search, case-insensitively, in order. */
export function searchPieces(text: string, query: string): TextPiece[] {
  const q = query.trim().toLowerCase();
  if (!q) return [{ text, match: null }];
  const lower = text.toLowerCase();
  const pieces: TextPiece[] = [];
  let from = 0;
  let match = 0;
  for (
    let at = lower.indexOf(q);
    at !== -1;
    at = lower.indexOf(q, at + q.length)
  ) {
    if (at > from) pieces.push({ text: text.slice(from, at), match: null });
    pieces.push({ text: text.slice(at, at + q.length), match });
    match += 1;
    from = at + q.length;
  }
  if (from < text.length) pieces.push({ text: text.slice(from), match: null });
  return pieces;
}
