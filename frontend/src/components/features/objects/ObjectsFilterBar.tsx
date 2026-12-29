"use client";

import { useId, useState } from "react";
import {
  BookmarkIcon,
  ChevronDownIcon,
  FunnelIcon,
  PlusIcon,
  TrashIcon,
} from "@heroicons/react/24/outline";

import { RefreshButton } from "@/components/ui/RefreshButton";
import { COLUMN_OPTIONS } from "@/components/features/objects/columns";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { FacetFilter } from "@/components/ui/FacetFilter";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@/components/ui/popover";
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
  const { search, recursive } = filter;
  const recursiveId = useId();
  return (
    <TableToolbar
      query={search}
      onQueryChange={(value) => onFilterChange({ search: value })}
      searchLabel="Search objects"
      placeholder="Search objects…"
      savedFacets={savedFacets}
      csv={csv}
      columns={{
        options: COLUMN_OPTIONS,
        visible: visibleColumns,
        onToggle: onToggleColumn,
      }}
      actions={
        <>
          <RefreshButton
            onClick={onRefresh}
            busy={loading}
            label="Refresh the object list"
          />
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
      <FiltersMenu
        filter={filter}
        onFilterChange={onFilterChange}
        facets={facets}
        tagOptions={tagOptions}
        tagCounts={tagCounts}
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

/**
 * Everything that narrows the objects besides the search, behind one button
 * that says how many are on. Set side by side they took a row of their own,
 * above a list that is mostly read without them.
 */
function FiltersMenu({
  filter: { tag, meta },
  onFilterChange,
  facets,
  tagOptions,
  tagCounts,
}: Pick<
  ObjectsFilterBarProps,
  "filter" | "onFilterChange" | "facets" | "tagOptions"
> & { tagCounts: NonNullable<ObjectsFilterBarProps["tagCounts"]> }) {
  const metaId = useId();
  const active =
    facets.filter((f) => f.selected.length > 0).length +
    (tag ? 1 : 0) +
    (meta ? 1 : 0);
  return (
    <Popover>
      <PopoverTrigger asChild>
        <Button
          type="button"
          variant={active > 0 ? "secondary" : "outline"}
          aria-label={active > 0 ? `Filters, ${active} on` : "Filters"}
        >
          <FunnelIcon className="size-4" />
          Filters
          {active > 0 ? (
            <span className="rounded-full bg-primary px-1.5 text-xs text-primary-foreground tabular-nums">
              {active}
            </span>
          ) : null}
          <ChevronDownIcon className="size-3.5 opacity-60" />
        </Button>
      </PopoverTrigger>
      <PopoverContent align="start" aria-label="Filters" className="gap-4 p-4">
        <div className="flex flex-col gap-2 *:w-full *:justify-start [&_svg:last-child]:ml-auto">
          {facets.map(({ id, ...facet }) => (
            <FacetFilter key={id} {...facet} />
          ))}
        </div>
        {tagOptions.length > 0 && (
          <div className="space-y-1.5">
            <Label>Tag</Label>
            <Select
              aria-label="Filter by tag"
              className="w-full"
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
          </div>
        )}
        <div className="space-y-1.5">
          <Label htmlFor={metaId}>Metadata</Label>
          <MetadataFilterInput
            id={metaId}
            value={meta}
            onCommit={(value) => onFilterChange({ meta: value })}
          />
        </div>
      </PopoverContent>
    </Popover>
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
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button type="button" variant="outline">
          <BookmarkIcon className="size-4" />
          Views
          <ChevronDownIcon className="size-3 opacity-50" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-72">
        {views.length === 0 && (
          <p className="px-1.5 py-1 text-sm text-muted-foreground">
            No saved views yet.
          </p>
        )}
        {views.map((view) => (
          <div key={view.name} className="flex items-center gap-1">
            <DropdownMenuItem
              className="min-w-0 flex-1"
              onSelect={() => onApply(view)}
            >
              <span className="truncate">{view.name}</span>
            </DropdownMenuItem>
            {/* An item of its own, so the arrow keys reach it too. */}
            <DropdownMenuItem
              variant="destructive"
              aria-label={`Delete view ${view.name}`}
              onSelect={(e) => {
                // The menu stays open, with the rest of the views.
                e.preventDefault();
                onDelete(view.name);
              }}
            >
              <TrashIcon className="size-4" />
            </DropdownMenuItem>
          </div>
        ))}
        <DropdownMenuSeparator />
        <DropdownMenuItem onSelect={onSave}>
          <PlusIcon className="size-4" />
          Save this view
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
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
  id,
  value,
  onCommit,
}: {
  id?: string;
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
      id={id}
      type="text"
      aria-label="Filter by metadata"
      placeholder="key=value"
      value={draft}
      onChange={(e) => setDraft(e.target.value)}
      onBlur={commit}
      onKeyDown={(e) => {
        if (e.key === "Enter") commit();
      }}
    />
  );
}
