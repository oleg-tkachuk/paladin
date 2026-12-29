"use client";

import { useId, useState } from "react";
import {
  ArrowPathIcon,
  BookmarkIcon,
  ChevronDownIcon,
  PlusIcon,
  TrashIcon,
} from "@heroicons/react/24/outline";

import { COLUMN_OPTIONS } from "@/components/features/objects/columns";
import { Button, buttonVariants } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dropdown } from "@/components/ui/Dropdown";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/Select";
import { TableToolbar } from "@/components/ui/TableToolbar";
import type { FacetControl, SavedFacets } from "@/hooks/useTableFacets";
import { tagOptionLabel } from "@/lib/objectFacets";
import type { CsvExport } from "@/lib/table/csv";
import {
  FACET_COUNTING,
  type FacetCounting,
  type FacetCounts,
} from "@/lib/table/facets";
import { cn } from "@/lib/utils";

/** The tag select's value for no tag filter. */
const ALL_TAGS = "all";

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
  /** What the page does with the list, set after the refresh. */
  actions?: React.ReactNode;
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
  actions,
}: ObjectsFilterBarProps) {
  const { search, tag, meta, recursive } = filter;
  const recursiveId = useId();
  return (
    <TableToolbar
      query={search}
      onQueryChange={(value) => onFilterChange({ search: value })}
      searchLabel="Search objects"
      placeholder="Search objects…"
      facets={facets}
      savedFacets={savedFacets}
      csv={csv}
      columns={{
        options: COLUMN_OPTIONS,
        visible: visibleColumns,
        onToggle: onToggleColumn,
      }}
      actions={
        <>
          <Button
            variant="outline"
            size="icon"
            onClick={onRefresh}
            aria-label="Refresh the object list"
            title="Refresh the object list"
          >
            <ArrowPathIcon
              className={cn("size-4", loading && "animate-spin")}
            />
          </Button>
          {actions}
        </>
      }
    >
      <label
        htmlFor={recursiveId}
        className="flex cursor-pointer items-center gap-2 px-1 text-sm select-none"
      >
        <Checkbox
          id={recursiveId}
          checked={recursive}
          onCheckedChange={(on) => onFilterChange({ recursive: on === true })}
        />
        Include subfolders
      </label>
      {tagOptions.length > 0 && (
        <Select
          aria-label="Filter by tag"
          options={[
            { value: ALL_TAGS, label: "All tags" },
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
          value={tag || ALL_TAGS}
          onChange={(v) =>
            onFilterChange({ tag: v === ALL_TAGS ? undefined : v })
          }
        />
      )}
      <MetadataFilterInput
        value={meta}
        onCommit={(value) => onFilterChange({ meta: value })}
      />
      <SavedViewsMenu
        views={savedViews}
        onApply={onApplyView}
        onDelete={onDeleteView}
        onSave={onSaveView}
      />
    </TableToolbar>
  );
}

/** The filters saved under a name on this browser, and saving another. */
function SavedViewsMenu({
  views,
  onApply,
  onDelete,
  onSave,
}: {
  views: SavedView[];
  onApply: (view: SavedView) => void;
  onDelete: (name: string) => void;
  onSave: () => void;
}) {
  return (
    <Dropdown align="right" width="w-72">
      <Dropdown.Trigger
        className={cn(buttonVariants({ variant: "outline" }), "h-9 gap-2")}
      >
        <BookmarkIcon className="size-4" />
        Views
        <ChevronDownIcon className="size-3 opacity-50" />
      </Dropdown.Trigger>
      <Dropdown.Menu className="space-y-1 p-2">
        {views.length === 0 && (
          <p className="px-3 py-2 text-sm text-muted-foreground">
            No saved views yet.
          </p>
        )}
        {views.map((view) => (
          <Dropdown.Item
            key={view.name}
            className="group/view p-0"
            // On the item, which takes Enter and Space; a click handler on
            // an inner div applied the view for a mouse only.
            onClick={() => onApply(view)}
          >
            <div className="flex w-full items-center justify-between gap-3 px-3 py-2 text-sm">
              <span className="min-w-0 truncate">{view.name}</span>
              <button
                type="button"
                aria-label={`Delete view ${view.name}`}
                onClick={(e) => {
                  e.stopPropagation();
                  onDelete(view.name);
                }}
                onKeyDown={(e) => e.stopPropagation()}
                className="p-1 text-muted-foreground transition-colors hover:text-destructive"
              >
                <TrashIcon className="size-4" />
              </button>
            </div>
          </Dropdown.Item>
        ))}
        <div className="my-1 h-px bg-border" />
        <Dropdown.Item onClick={onSave}>
          <span className="flex items-center gap-2 text-sm text-primary">
            <PlusIcon className="size-4" />
            Save this view
          </span>
        </Dropdown.Item>
      </Dropdown.Menu>
    </Dropdown>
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
    <Input
      type="text"
      aria-label="Filter by metadata"
      placeholder="metadata key=value"
      className="w-44"
      value={draft}
      onChange={(e) => setDraft(e.target.value)}
      onBlur={commit}
      onKeyDown={(e) => {
        if (e.key === "Enter") commit();
      }}
    />
  );
}
