// The bar above a table: a search box, any further filters the page brings,
// its facets (FacetFilter) or a set of choices to pick one from, how many rows
// show, and last the
// page's own actions (refresh, create), kept apart from the filters. Controlled and presentational — the page
// owns the query and the filter, whether it filters in the browser
// (useTableView) or on the server, so every table looks and behaves alike.
import type React from "react";
import {
  BookmarkIcon,
  MagnifyingGlassIcon,
  XMarkIcon,
} from "@heroicons/react/24/outline";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { cn } from "@/lib/utils";
import {
  TablePrefsMenu,
  type ColumnChoices,
} from "@/components/ui/TablePrefsMenu";
import { FacetFilter } from "@/components/ui/FacetFilter";
import { ExportCsvButton } from "@/components/ui/ExportCsvButton";
import type { CsvExport } from "@/lib/table/csv";
import { useToolbarHeight } from "@/hooks/useToolbarHeight";
import type { FacetControl, SavedFacets } from "@/hooks/useTableFacets";
import { CLEAR_FILTERS_LABEL } from "@/components/ui/EmptyState";
import { TABLE_SEARCH_ATTR } from "@/lib/tableKeys";
import { FROSTED, STICKY_BELOW_TOPBAR } from "@/lib/ui/states";

/** Says the list opened on facet choices saved from an earlier visit. */
export const SAVED_FACETS_LABEL = "Saved filters";
const SAVED_FACETS_HINT =
  "The filters chosen on an earlier visit open this list until cleared.";

/**
 * Says the list opened on facet choices saved from an earlier visit, and
 * clears them; for a list's own filter bar as for TableToolbar.
 */
export function SavedFacetsChip({ saved }: { saved: SavedFacets }) {
  return (
    <span
      className="inline-flex items-center gap-1 rounded-md border border-dashed px-2 py-1 text-xs text-muted-foreground"
      title={SAVED_FACETS_HINT}
    >
      <BookmarkIcon className="size-3.5" />
      {SAVED_FACETS_LABEL}
      <button
        type="button"
        onClick={saved.clear}
        className="ml-1 font-medium text-foreground underline-offset-2 hover:underline"
      >
        {CLEAR_FILTERS_LABEL}
      </button>
    </span>
  );
}

/** One choice of a toolbar filter. */
export interface ToolbarFilterOption<V extends string> {
  value: V;
  label: string;
}

interface TableToolbarProps<V extends string> {
  query: string;
  onQueryChange: (q: string) => void;
  /** Says what the search looks in, e.g. "Search by application or plane…". */
  placeholder: string;
  /** Names the search box for assistive technology. */
  searchLabel: string;
  /** Choices narrowing the rows, one of which is always selected. */
  filter?: {
    label: string;
    options: readonly ToolbarFilterOption<V>[];
    value: V;
    onChange: (v: V) => void;
  };
  /**
   * The list's facets, from useTableFacets: a menu each, its answers counted.
   * A page offers these or `filter`, not both.
   */
  facets?: readonly FacetControl[];
  /**
   * The facet choices saved from an earlier visit, from useTableFacets: the
   * bar says they are on and clears them. Null or omitted, it says nothing.
   */
  savedFacets?: SavedFacets | null;
  /** The rows showing and the rows loaded; omitted, no count shows. */
  count?: { shown: number; total: number };
  /** Further filters, such as a select, set between the search and the rest. */
  children?: React.ReactNode;
  /**
   * The rows the list shows, as an export (csvExport): every page of them,
   * after the search and the facets, in the sort. Omitted, no export shows.
   */
  csv?: CsvExport;
  /** The columns the list can hide, offered in its settings menu. */
  columns?: ColumnChoices;
  /** The page's actions on the list, set at the end of the bar. */
  actions?: React.ReactNode;
  className?: string;
}

export function TableToolbar<V extends string>({
  query,
  onQueryChange,
  placeholder,
  searchLabel,
  filter,
  facets,
  savedFacets,
  count,
  children,
  csv,
  columns,
  actions,
  className,
}: TableToolbarProps<V>) {
  const bar = useToolbarHeight<HTMLDivElement>();
  return (
    // Stays in view down a long list, frosted over the rows behind it.
    <div
      ref={bar}
      className={cn(
        STICKY_BELOW_TOPBAR,
        FROSTED,
        "-mx-1 flex flex-wrap items-center gap-2 px-1 py-2",
        className,
      )}
    >
      <div className="relative min-w-60 flex-1">
        <MagnifyingGlassIcon className="pointer-events-none absolute left-2.5 top-1/2 size-4 -translate-y-1/2 text-muted-foreground" />
        <Input
          type="search"
          // `/` focuses it from anywhere on the page (useGlobalShortcuts).
          {...{ [TABLE_SEARCH_ATTR]: true }}
          aria-label={searchLabel}
          placeholder={placeholder}
          value={query}
          onChange={(e) => onQueryChange(e.target.value)}
          // The browser's own clear button would sit beside the one below.
          className="pl-9 pr-8 [&::-webkit-search-cancel-button]:appearance-none"
        />
        {query ? (
          <button
            type="button"
            aria-label="Clear the search"
            onClick={() => onQueryChange("")}
            className="absolute right-2 top-1/2 -translate-y-1/2 rounded text-muted-foreground hover:text-foreground"
          >
            <XMarkIcon className="size-4" />
          </button>
        ) : null}
      </div>
      {children}
      {facets?.map(({ id, ...facet }) => (
        <FacetFilter key={id} {...facet} />
      ))}
      {savedFacets ? <SavedFacetsChip saved={savedFacets} /> : null}
      {filter ? (
        <div
          role="group"
          aria-label={filter.label}
          className="flex flex-wrap gap-1"
        >
          {filter.options.map((o) => (
            <Button
              key={o.value}
              type="button"
              size="sm"
              variant={o.value === filter.value ? "secondary" : "ghost"}
              aria-pressed={o.value === filter.value}
              onClick={() => filter.onChange(o.value)}
            >
              {o.label}
            </Button>
          ))}
        </div>
      ) : null}
      {count ? (
        <span
          className="text-xs tabular-nums text-muted-foreground"
          aria-live="polite"
        >
          {count.shown === count.total
            ? `${count.total} shown`
            : `${count.shown} of ${count.total}`}
        </span>
      ) : null}
      <div className="ml-auto flex items-center gap-2">
        {/* The table's own menu, when the list is in a TableScope. */}
        <TablePrefsMenu columns={columns} />
        {csv ? <ExportCsvButton csv={csv} /> : null}
        {actions}
      </div>
    </div>
  );
}
