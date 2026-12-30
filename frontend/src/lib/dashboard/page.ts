// The first page of a list a card shows, and what may be said of the whole.

/** The rows read, and whether the server has more. */
export interface CountedPage<T> {
  rows: readonly T[];
  more: boolean;
}

/** How many there are: "3", or "5+" when the page is not the whole list. */
export function countLabel(page: CountedPage<unknown>): string {
  return `${page.rows.length}${page.more ? "+" : ""}`;
}
