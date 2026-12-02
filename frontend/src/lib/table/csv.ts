// A list as CSV: the columns a table renders, the rows it shows, in its order.
// RFC 4180 text — fields joined by commas, records ended by CRLF, a field
// holding a comma, a quote or a line break quoted with its quotes doubled —
// with one departure a spreadsheet makes necessary: a cell that would open as
// a formula is written as text. Pure, so every list exports the same way and
// the rules are tested once.
import {
  collectPages,
  EXPORT_LIMITS,
  type FetchListPage,
  type WalkLimits,
} from "./pages";

/** One column of an export: the header the table shows and a row's text. */
export interface CsvColumn<R> {
  header: string;
  text: (row: R) => string;
}

/** The media type of an export, as the download names it. */
export const CSV_MIME_TYPE = "text/csv;charset=utf-8";

/** The file name ending of an export. */
export const CSV_EXTENSION = ".csv";

/**
 * Leads the file, so a spreadsheet reads it as UTF-8 rather than guessing a
 * legacy code page and garbling every name outside ASCII.
 */
export const CSV_BYTE_ORDER_MARK = "﻿";

const FIELD_SEPARATOR = ",";
const RECORD_SEPARATOR = "\r\n";
const QUOTE = '"';
const ESCAPED_QUOTE = '""';

/**
 * The first characters a spreadsheet reads as the start of a formula (=, +,
 * -, @; | and % in some), or as a way to hide one (a leading tab, line break
 * or form feed), after OWASP's CSV injection guidance.
 */
const FORMULA_LEADS: readonly string[] = [
  "=",
  "+",
  "-",
  "@",
  "|",
  "%",
  "\t",
  "\r",
  "\n",
  "\v",
  "\f",
];

/**
 * What a spreadsheet strips from the start of a value before it evaluates
 * it: blanks and control characters (U+0000–U+0020), the no-break space and
 * a byte order mark. " =1+1" is a formula once they are gone.
 */
const STRIPPED_LEAD = /^[\u0000-  ﻿]+/;

/** Put before a cell that would open as a formula, so it opens as text. */
const FORMULA_GUARD = "'";

const leadsAFormula = (text: string) =>
  FORMULA_LEADS.some((lead) => text.startsWith(lead));

/**
 * The text as a spreadsheet will show it, never as a formula it runs: a
 * formula lead, as written or once the stripped lead is gone, gets the guard
 * before the text as it was.
 */
export function neutraliseFormula(text: string): string {
  return leadsAFormula(text) || leadsAFormula(text.replace(STRIPPED_LEAD, ""))
    ? `${FORMULA_GUARD}${text}`
    : text;
}

/**
 * One field: neutralised first, then quoted. Every field is quoted, not only
 * the ones RFC 4180 requires, so a reader splitting on ; or a tab, as some
 * locales do, still reads one cell and never an unguarded piece of one.
 */
export function csvField(text: string): string {
  const safe = neutraliseFormula(text);
  return `${QUOTE}${safe.replaceAll(QUOTE, ESCAPED_QUOTE)}${QUOTE}`;
}

function record(fields: readonly string[]): string {
  return fields.map(csvField).join(FIELD_SEPARATOR) + RECORD_SEPARATOR;
}

/** The header record, then one record per row, in the order given. */
export function toCsv<R>(
  columns: readonly CsvColumn<R>[],
  rows: readonly R[],
): string {
  return (
    record(columns.map((c) => c.header)) +
    rows.map((row) => record(columns.map((c) => c.text(row)))).join("")
  );
}

/** Pads a date part to two digits. */
const TWO_DIGITS = 2;
const pad = (n: number) => String(n).padStart(TWO_DIGITS, "0");

/** Anything but letters, digits and dashes in a list's name. */
const UNSAFE_IN_FILE_NAME = /[^a-z0-9-]+/g;
/** Dashes left at either end once the unsafe characters became dashes. */
const EDGE_DASHES = /^-+|-+$/g;
/** Stands for a list whose name leaves nothing a file name may hold. */
const UNNAMED_LIST = "export";

/** Joins the parts of a list's name, and the name to its date in a file. */
const NAME_SEPARATOR = "-";

/**
 * The name of a list within one resource — a tenant's buckets — so its
 * export says whose rows it holds: acme-buckets.
 */
export function scopedListName(scope: string, list: string): string {
  return `${scope}${NAME_SEPARATOR}${list}`;
}

/** Marks the file of an export the row limit cut short. */
const PARTIAL_MARK = "partial";

/**
 * The file an export downloads as: the list's name and the local time it
 * was taken, as in users-20261124-153012.csv, so two exports sort in the
 * order they were made and neither overwrites the other. A file cut short
 * says so in its name — users-partial-20261124-153012.csv — wherever it is
 * later opened.
 */
export function csvFileName(name: string, at: Date, partial = false): string {
  const slug =
    name
      .toLowerCase()
      .replace(UNSAFE_IN_FILE_NAME, NAME_SEPARATOR)
      .replace(EDGE_DASHES, "") || UNNAMED_LIST;
  const date = `${at.getFullYear()}${pad(at.getMonth() + 1)}${pad(at.getDate())}`;
  const time = `${pad(at.getHours())}${pad(at.getMinutes())}${pad(at.getSeconds())}`;
  return (
    [slug, ...(partial ? [PARTIAL_MARK] : []), date, time].join(
      NAME_SEPARATOR,
    ) + CSV_EXTENSION
  );
}

/** An export's text, as built when the button is pressed. */
export interface CsvFile {
  text: string;
  /** The rows the file holds. */
  rowCount: number;
  /** The row limit stopped it while the list held more. */
  truncated: boolean;
}

/**
 * What a toolbar's export button takes: the list's name, the rows on hand,
 * and the file, built only when asked for — from the rows on hand, or from
 * every page the server holds when `more` says they are not all loaded.
 */
export interface CsvExport {
  name: string;
  /** The rows the list holds on screen. */
  rowCount: number;
  /** The server holds rows the screen has not loaded; the file reads them. */
  more: boolean;
  build: (signal: AbortSignal) => Promise<CsvFile>;
}

/** An export of `rows` through `columns`, as the toolbar takes it. */
export function csvExport<R>(
  name: string,
  columns: readonly CsvColumn<R>[],
  rows: readonly R[],
): CsvExport {
  return {
    name,
    rowCount: rows.length,
    more: false,
    build: async () => ({
      text: toCsv(columns, rows),
      rowCount: rows.length,
      truncated: false,
    }),
  };
}

/** A server-paged list's export: what it shows, and how to read it all. */
export interface PagedCsvSource<R> {
  name: string;
  columns: readonly CsvColumn<R>[];
  /** The rows the list shows, after its search, from the pages loaded. */
  shown: readonly R[];
  /** The server holds pages the list has not loaded. */
  more: boolean;
  /** The list's own request, a page at a time. */
  fetchPage: FetchListPage<R>;
  /**
   * What the list does to its rows on the client — its search, its sort —
   * applied to every row read, so the file holds what the list would show.
   */
  view: (rows: readonly R[]) => readonly R[];
  /** How far the walk goes; EXPORT_LIMITS unless a test says. */
  limits?: WalkLimits;
}

/**
 * The export of a list the server pages: the whole filtered result set.
 * With every page loaded it writes the rows shown; otherwise it reads every
 * page with the list's own request, applies the list's own view to them,
 * and marks the file partial if a limit stopped it.
 */
export function pagedCsvExport<R>({
  name,
  columns,
  shown,
  more,
  fetchPage,
  view,
  limits = EXPORT_LIMITS,
}: PagedCsvSource<R>): CsvExport {
  if (!more) return csvExport(name, columns, shown);
  return {
    name,
    rowCount: shown.length,
    more,
    build: async (signal) => {
      const read = await collectPages(fetchPage, limits, signal);
      const rows = view(read.rows);
      return {
        text: toCsv(columns, rows),
        rowCount: rows.length,
        truncated: read.truncated,
      };
    },
  };
}
