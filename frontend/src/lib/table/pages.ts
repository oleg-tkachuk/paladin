// Every page of a server-paged list, read for a file rather than for the
// screen: the list's own request, page after page, until the server has no
// next page or the rows reach a limit. The page on screen keeps its own
// pages; this walk never touches them, so a live list does not start asking
// again for every page an export read.

/** One page of a listing: its rows, and the token of the next, if any. */
export interface ListPage<R> {
  rows: readonly R[];
  /** The next page's token; empty or undefined when this page is the last. */
  next: string | undefined;
}

/** Reads the page at `token` ("" for the first), cancelled by `signal`. */
export type FetchListPage<R> = (
  token: string,
  signal: AbortSignal,
) => Promise<ListPage<R>>;

/** What a walk read: the rows, and whether the server held more of them. */
export interface CollectedPages<R> {
  rows: R[];
  /** The limit stopped the walk while the server still had rows. */
  truncated: boolean;
}

/**
 * The page size an export asks for: the most one page may hold
 * (common.v1.PageRequest.page_size, lte 1000), so a file costs the fewest
 * requests.
 */
export const EXPORT_PAGE_SIZE = 1000;

/**
 * The most rows one export reads, ten pages at EXPORT_PAGE_SIZE. Past it the
 * file is marked partial: a list that long is narrowed by its filters first.
 */
export const EXPORT_ROW_LIMIT = 10_000;

/** The token that asks for a listing's first page. */
const FIRST_PAGE = "";

/**
 * Reads page after page until the last, or until `limit` rows are in hand
 * while the server still has a next page — then the rows are cut at the
 * limit and marked truncated. A failed or cancelled page rejects the whole
 * walk, so no caller writes a short file as if it were whole.
 */
export async function collectPages<R>(
  fetchPage: FetchListPage<R>,
  limit: number,
  signal: AbortSignal,
): Promise<CollectedPages<R>> {
  const rows: R[] = [];
  let token = FIRST_PAGE;
  for (;;) {
    signal.throwIfAborted();
    const page = await fetchPage(token, signal);
    rows.push(...page.rows);
    const next = page.next ?? "";
    if (rows.length > limit || (rows.length === limit && next)) {
      return { rows: rows.slice(0, limit), truncated: true };
    }
    if (!next) return { rows, truncated: false };
    token = next;
  }
}
