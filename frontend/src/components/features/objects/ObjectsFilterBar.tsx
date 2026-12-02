"use client";

import { ExportCsvButton } from "@/components/ui/ExportCsvButton";
import type { CsvExport } from "@/lib/table/csv";
import { COLUMN_OPTIONS } from "@/components/features/objects/columns";
import {
  MagnifyingGlassIcon,
  FunnelIcon,
  ArrowPathIcon,
  DocumentIcon,
  EllipsisVerticalIcon,
  CheckIcon,
  ChevronDownIcon,
  PlusIcon,
  TrashIcon,
} from "@heroicons/react/24/outline";
import { useState } from "react";
import { Select } from "@/components/ui/Select";
import { TablePrefsMenu } from "@/components/ui/TablePrefsMenu";
import { Dropdown } from "@/components/ui/Dropdown";
import { FacetFilter } from "@/components/ui/FacetFilter";
import { SavedFacetsChip } from "@/components/ui/TableToolbar";
import type { FacetControl, SavedFacets } from "@/hooks/useTableFacets";
import { tagOptionLabel } from "@/lib/objectFacets";
import {
  FACET_COUNTING,
  type FacetCounting,
  type FacetCounts,
} from "@/lib/table/facets";

/** No counts: the tags are offered by name alone. */
const NO_TAG_COUNTS = {
  counts: new Map(),
  counting: FACET_COUNTING.withheld,
  truncated: false,
} as const;

interface SavedView {
  name: string;
  filters: {
    search?: string;
    status?: string | string[];
    tag?: string;
    type?: string | string[];
    meta?: string;
    recursive?: boolean;
  };
}

/**
 * The object-list filter values, collapsed into one object. `tag` and `meta`
 * are "key=value" filters, each undefined when unfiltered. The status and
 * content type are facets the server counts, and come as `facets`.
 */
export interface FilterState {
  search: string;
  tag: string | undefined;
  meta: string | undefined;
  recursive: boolean;
}

interface ObjectsFilterBarProps {
  /** The filter values, bundled. */
  filter: FilterState;
  /** Apply a single-field patch — the bar always changes one field at a time. */
  onFilterChange: (patch: Partial<FilterState>) => void;
  /** The status and content-type facets, counted by the server. */
  facets: readonly FacetControl[];
  /** The facet choices remembered from an earlier visit, when any. */
  savedFacets?: SavedFacets | null;
  /** Distinct "key=value" pairs seen across loaded objects. */
  tagOptions: string[];
  /** How many objects of the listing carry each tag, as the server counted. */
  tagCounts?: {
    counts: FacetCounts;
    counting: FacetCounting;
    truncated: boolean;
  };
  visibleColumns: Set<string>;
  onToggleColumn: (col: string) => void;
  savedViews: SavedView[];
  onApplyView: (view: SavedView) => void;
  onDeleteView: (name: string) => void;
  onSaveView: () => void;
  loading: boolean;
  onRefresh: () => void;
  /**
   * The objects the list shows, as an export (pagedCsvExport): every page of
   * the listing, in the columns not hidden. Omitted, no export shows.
   */
  csv?: CsvExport;
}

export function ObjectsFilterBar({
  filter,
  onFilterChange,
  facets,
  savedFacets,
  tagOptions,
  tagCounts = NO_TAG_COUNTS,
  visibleColumns,
  onToggleColumn,
  savedViews,
  onApplyView,
  onDeleteView,
  onSaveView,
  loading,
  onRefresh,
  csv,
}: ObjectsFilterBarProps) {
  // Re-derive the per-field values + setters from the bundled filter so the
  // markup below stays unchanged. Each setter emits a single-field patch.
  const { search, tag, meta, recursive } = filter;
  const onSearchChange = (value: string) => onFilterChange({ search: value });
  const onTagChange = (value: string | undefined) =>
    onFilterChange({ tag: value });
  const onRecursiveChange = (value: boolean) =>
    onFilterChange({ recursive: value });
  return (
    <div className="flex flex-col gap-3 bg-card/30 border border-border rounded-2xl p-4">
      {/* The refresh sits with the search, on the line every width keeps:
          last in the wrapping filter row, it fell onto a line of its own. */}
      <div className="flex items-center gap-2" data-testid="objects-search-row">
        <div className="flex-1 min-w-0 relative group">
          <MagnifyingGlassIcon className="w-4 h-4 absolute left-3 top-1/2 -translate-y-1/2 text-muted-foreground group-focus-within:text-primary transition-colors" />
          <input
            type="text"
            placeholder="Search objects..."
            className="w-full bg-foreground/5 border border-border rounded-xl pl-10 pr-4 py-2 text-sm text-foreground focus:outline-none focus:border-primary/50 focus:bg-foreground/[0.08] transition-all"
            value={search}
            onChange={(e) => onSearchChange(e.target.value)}
          />
        </div>
        <button
          type="button"
          onClick={() => onRefresh()}
          aria-label="Refresh the object list"
          title="Refresh the object list"
          className="shrink-0 p-2.5 text-muted-foreground hover:text-foreground bg-foreground/5 border border-border rounded-xl transition-colors"
        >
          <ArrowPathIcon
            className={`w-4 h-4 ${loading ? "animate-spin" : ""}`}
          />
        </button>
      </div>

      <div className="flex flex-wrap items-center gap-2">
        <FunnelIcon className="w-4 h-4 text-muted-foreground" />

        <div className="flex items-center gap-2 px-3 py-2 bg-foreground/5 border border-border rounded-xl">
          <input
            id="recursive-toggle"
            type="checkbox"
            className="rounded border-border bg-foreground/5 text-primary focus:ring-offset-0 focus:ring-primary focus:ring-opacity-50 cursor-pointer w-3.5 h-3.5"
            checked={recursive}
            onChange={(e) => onRecursiveChange(e.target.checked)}
          />
          <label
            htmlFor="recursive-toggle"
            className="text-xs font-medium text-muted-foreground cursor-pointer select-none"
          >
            Recursive
          </label>
        </div>

        {facets.map(({ id, ...facet }) => (
          <FacetFilter key={id} {...facet} />
        ))}
        {savedFacets ? <SavedFacetsChip saved={savedFacets} /> : null}

        {tagOptions.length > 0 && (
          <Select
            aria-label="Filter by tag"
            options={[
              { value: "all", label: "All Tags" },
              ...tagOptions.map((t) => ({
                value: t,
                label: tagOptionLabel(
                  t,
                  tagCounts.counts,
                  tagCounts.counting,
                  tagCounts.truncated,
                ),
              })),
            ]}
            value={tag || "all"}
            onChange={(val) => onTagChange(val === "all" ? undefined : val)}
          />
        )}

        <MetadataFilterInput
          value={meta}
          onCommit={(value) => onFilterChange({ meta: value })}
        />

        <Dropdown align="right" width="w-72">
          <Dropdown.Trigger className="flex items-center gap-2 px-3 py-2 bg-foreground/5 border border-border rounded-xl text-muted-foreground hover:text-foreground transition-all">
            <DocumentIcon className="w-4 h-4" />
            <span className="text-xs font-medium">Views</span>
            <ChevronDownIcon className="w-3 h-3 ml-1 opacity-50" />
          </Dropdown.Trigger>
          <Dropdown.Menu className="p-2 space-y-1">
            {savedViews.length === 0 && (
              <div className="p-4 text-center">
                <p className="text-xs text-muted-foreground font-semibold uppercase tracking-wider">
                  No Saved Views
                </p>
              </div>
            )}
            {savedViews.map((view) => (
              <Dropdown.Item
                key={view.name}
                className="group/view p-0"
                // On the item, which takes Enter and Space; a click handler on
                // an inner div applied the view for a mouse only.
                onClick={() => onApplyView(view)}
              >
                <div className="w-full flex items-center justify-between gap-3 px-4 py-3 text-xs font-bold uppercase tracking-wider text-foreground hover:text-foreground hover:bg-foreground/5 transition-all rounded-xl">
                  <div className="flex-1 cursor-pointer">{view.name}</div>
                  <button
                    type="button"
                    aria-label={`Delete view ${view.name}`}
                    onClick={(e) => {
                      e.stopPropagation();
                      onDeleteView(view.name);
                    }}
                    onKeyDown={(e) => e.stopPropagation()}
                    className="opacity-0 group-hover/view:opacity-100 focus-visible:opacity-100 p-1 hover:text-destructive transition-all"
                  >
                    <TrashIcon className="w-3 h-3" />
                  </button>
                </div>
              </Dropdown.Item>
            ))}
            <div className="h-px bg-foreground/5 my-1" />
            <Dropdown.Item onClick={onSaveView}>
              <div className="w-full flex items-center gap-3 px-4 py-3 text-xs font-bold uppercase tracking-wider text-primary hover:text-primary hover:bg-primary/5 transition-all rounded-xl">
                <PlusIcon className="w-4 h-4" />
                Save Current View
              </div>
            </Dropdown.Item>
          </Dropdown.Menu>
        </Dropdown>

        <Dropdown align="right" width="w-56">
          <Dropdown.Trigger className="flex items-center gap-2 px-3 py-2 bg-foreground/5 border border-border rounded-xl text-muted-foreground hover:text-foreground transition-all">
            <EllipsisVerticalIcon className="w-4 h-4" />
            <span className="text-xs font-medium">Layout</span>
          </Dropdown.Trigger>
          <Dropdown.Menu className="p-2 space-y-1">
            <div className="px-4 py-2 text-xs font-semibold text-muted-foreground uppercase tracking-wider border-b border-border mb-1">
              Table Columns
            </div>
            {COLUMN_OPTIONS.map((col) => (
              <Dropdown.Item
                key={col.id}
                onClick={() => onToggleColumn(col.id)}
                className="p-0"
                closeOnClick={false}
              >
                <div className="w-full flex items-center justify-between px-4 py-2.5 text-xs font-semibold text-foreground hover:text-foreground hover:bg-foreground/5 rounded-lg transition-all">
                  {col.label}
                  {visibleColumns.has(col.id) && (
                    <CheckIcon className="w-3.5 h-3.5 text-primary" />
                  )}
                </div>
              </Dropdown.Item>
            ))}
          </Dropdown.Menu>
        </Dropdown>

        <TablePrefsMenu />
        {csv ? <ExportCsvButton csv={csv} /> : null}
      </div>
    </div>
  );
}

/**
 * A "key=value" metadata facet. Applied on Enter or when the field loses
 * focus, not per keystroke: every applied value is a list request, and a
 * half-typed key matches nothing. Whitespace around the key is dropped (keys
 * are identifiers someone typed); the value is kept as typed. Clearing the
 * field clears the filter; text without "=" is left in the field, unapplied.
 */
export function MetadataFilterInput({
  value,
  onCommit,
}: {
  value: string | undefined;
  onCommit: (value: string | undefined) => void;
}) {
  const [draft, setDraft] = useState(value ?? "");
  const [synced, setSynced] = useState(value);
  // A saved view or the URL can change the applied value under the field.
  if (value !== synced) {
    setSynced(value);
    setDraft(value ?? "");
  }
  const commit = () => {
    if (draft.trim() === "") {
      if (value !== undefined) onCommit(undefined);
      return;
    }
    const eq = draft.indexOf("=");
    const key = eq > 0 ? draft.slice(0, eq).trim() : "";
    if (!key) return;
    const next = `${key}=${draft.slice(eq + 1)}`;
    if (next !== value) onCommit(next);
  };
  return (
    <input
      type="text"
      aria-label="Filter by metadata"
      placeholder="metadata key=value"
      className="w-44 bg-foreground/5 border border-border rounded-xl px-3 py-2 text-xs text-foreground focus:outline-none focus:border-primary/50 transition-all"
      value={draft}
      onChange={(e) => setDraft(e.target.value)}
      onBlur={commit}
      onKeyDown={(e) => {
        if (e.key === "Enter") commit();
      }}
    />
  );
}
