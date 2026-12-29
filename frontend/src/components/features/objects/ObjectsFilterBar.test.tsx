import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, within } from "@/test/utils";
import userEvent from "@testing-library/user-event";

import type { FacetControl } from "@/hooks/useTableFacets";
import { OBJECT_FACETS, OBJECT_FACET_TAG } from "@/lib/objectFacets";
import { FACET_COUNTING } from "@/lib/table/facets";

import { ObjectsFilterBar, type FilterState } from "./ObjectsFilterBar";
import { TableScope } from "@/components/ui/TableScope";
import { SAVED_FACETS_LABEL } from "@/components/ui/TableToolbar";
import { CLEAR_FILTERS_LABEL } from "@/components/ui/EmptyState";
import { EXPORT_CSV_LABEL } from "@/components/ui/ExportCsvButton";
import { csvExport } from "@/lib/table/csv";

const VIEW = { name: "Pending only", filters: { status: "pending" } };

// The page's two facets, uncounted, each with its own setter to assert on.
function facetControls(): FacetControl[] {
  return OBJECT_FACETS.map((f) => ({
    id: f.id,
    label: f.label,
    options: (f.options ?? []).map((o) => ({ ...o, count: 0 })),
    selected: [],
    onChange: vi.fn(),
    counting: FACET_COUNTING.withheld,
  }));
}

function barProps(filter: Partial<FilterState> = {}) {
  return {
    filter: {
      search: "",
      tag: undefined,
      meta: undefined,
      recursive: false,
      ...filter,
    },
    onFilterChange: vi.fn(),
    facets: facetControls(),
    tagOptions: [],
    visibleColumns: new Set<string>(),
    onToggleColumn: vi.fn(),
    savedViews: [VIEW],
    onApplyView: vi.fn(),
    onDeleteView: vi.fn(),
    onSaveView: vi.fn(),
    loading: false,
    onRefresh: vi.fn(),
  };
}

function bar(filter: Partial<FilterState> = {}) {
  const props = barProps(filter);
  render(<ObjectsFilterBar {...props} />);
  return props;
}

describe("ObjectsFilterBar remembered facets", () => {
  it("says the list opened on remembered choices, and clears them", async () => {
    const clear = vi.fn();
    render(<ObjectsFilterBar {...barProps()} savedFacets={{ clear }} />);
    const chip = screen.getByText(SAVED_FACETS_LABEL);
    await userEvent.click(
      within(chip).getByRole("button", { name: CLEAR_FILTERS_LABEL }),
    );
    expect(clear).toHaveBeenCalledOnce();
  });

  it("says nothing when the list opened on none", () => {
    bar();
    expect(screen.queryByText(SAVED_FACETS_LABEL)).toBeNull();
  });
});

describe("ObjectsFilterBar export", () => {
  it("offers the export it is handed, counting the objects loaded", () => {
    render(
      <ObjectsFilterBar
        {...barProps()}
        csv={csvExport("ok-1-objects", [], [{}, {}])}
      />,
    );
    expect(
      screen.getByRole("button", { name: EXPORT_CSV_LABEL }),
    ).toHaveAttribute("title", `${EXPORT_CSV_LABEL} (2 rows)`);
  });

  it("offers none when handed none", () => {
    bar();
    expect(screen.queryByRole("button", { name: EXPORT_CSV_LABEL })).toBeNull();
  });
});

describe("ObjectsFilterBar saved views", () => {
  // The click handler sat on a div inside the menu item, so Enter on the item
  // did nothing: a saved view could be applied with a mouse only.
  it("applies a view from the keyboard", async () => {
    const props = bar();
    await userEvent.click(screen.getByRole("button", { name: /Views/ }));
    screen.getByRole("menuitem", { name: "Pending only" }).focus();
    await userEvent.keyboard("{Enter}");
    expect(props.onApplyView).toHaveBeenCalledWith(VIEW);
  });

  it("names the delete item, and deleting does not apply the view", async () => {
    const props = bar();
    await userEvent.click(screen.getByRole("button", { name: /Views/ }));
    await userEvent.click(
      screen.getByRole("menuitem", { name: "Delete view Pending only" }),
    );
    expect(props.onDeleteView).toHaveBeenCalledWith("Pending only");
    expect(props.onApplyView).not.toHaveBeenCalled();
  });
});

describe("ObjectsFilterBar content type and metadata", () => {
  it("offers every content category as a facet, Other among them", async () => {
    const props = bar();
    await userEvent.click(
      screen.getByRole("button", { name: "Filter by content type" }),
    );
    const options = screen
      .getAllByRole("menuitemcheckbox")
      .map((o) => o.getAttribute("aria-label"));
    expect(options).toEqual([
      "Images",
      "Video",
      "Audio",
      "Text",
      "PDF",
      "JSON",
      "Other",
    ]);
    await userEvent.click(
      screen.getByRole("menuitemcheckbox", { name: "Images" }),
    );
    expect(props.facets[1]!.onChange).toHaveBeenLastCalledWith(["image"]);
    expect(props.onFilterChange).not.toHaveBeenCalled();
  });

  it("applies a metadata facet on Enter, not per keystroke", async () => {
    const props = bar();
    const input = screen.getByRole("textbox", { name: "Filter by metadata" });
    await userEvent.type(input, " owner =ops");
    expect(props.onFilterChange).not.toHaveBeenCalled();
    await userEvent.keyboard("{Enter}");
    expect(props.onFilterChange).toHaveBeenCalledTimes(1);
    expect(props.onFilterChange).toHaveBeenCalledWith({ meta: "owner=ops" });
  });

  it("leaves text without a key unapplied, and clears on an empty field", async () => {
    const props = bar({ meta: "owner=ops" });
    const input = screen.getByRole("textbox", { name: "Filter by metadata" });
    expect(input).toHaveValue("owner=ops");
    await userEvent.clear(input);
    await userEvent.type(input, "no-separator");
    await userEvent.tab();
    expect(props.onFilterChange).not.toHaveBeenCalled();
    await userEvent.clear(input);
    await userEvent.tab();
    expect(props.onFilterChange).toHaveBeenCalledWith({ meta: undefined });
  });
});

describe("ObjectsFilterBar layout", () => {
  // The status, type and metadata filters sat in a row that could not wrap,
  // so on a narrow screen the metadata field ran past the card and the window.
  // jsdom has no layout, so this pins the class that lets the row wrap; the
  // overflow itself was measured in a browser.
  it("lets the filter row wrap", () => {
    bar();
    const row = screen.getByLabelText("Filter by metadata").parentElement!;
    expect(row).toHaveClass("flex-wrap");
  });
});

describe("ObjectsFilterBar status", () => {
  // A failed object is deleted, so there is no FAILED state to filter on.
  it("offers the states an object can be in, and no Failed", async () => {
    bar();
    await userEvent.click(
      screen.getByRole("button", { name: "Filter by status" }),
    );
    const options = screen
      .getAllByRole("menuitemcheckbox")
      .map((o) => o.getAttribute("aria-label"));
    // Deleted objects are the trash's, which lists them on a page of its own.
    expect(options).toEqual(["Pending", "Available"]);
  });
});

describe("ObjectsFilterBar toolbar", () => {
  it("is searched, refreshed and acted on like every other list", async () => {
    const props = barProps();
    render(<ObjectsFilterBar {...props} actions={<button>Upload</button>} />);
    fireEvent.change(
      screen.getByRole("searchbox", { name: "Search objects" }),
      { target: { value: "report" } },
    );
    expect(props.onFilterChange).toHaveBeenCalledWith({ search: "report" });
    await userEvent.click(
      screen.getByRole("button", { name: "Refresh the object list" }),
    );
    expect(props.onRefresh).toHaveBeenCalled();
    expect(screen.getByRole("button", { name: "Upload" })).toBeInTheDocument();
  });

  it("lists the subfolders' objects too when asked", async () => {
    const props = bar();
    await userEvent.click(
      screen.getByRole("checkbox", { name: "Include subfolders" }),
    );
    expect(props.onFilterChange).toHaveBeenCalledWith({ recursive: true });
  });

  it("offers its columns in the list's settings menu", async () => {
    const props = barProps();
    render(
      <TableScope id="objects">
        <ObjectsFilterBar {...props} visibleColumns={new Set(["size"])} />
      </TableScope>,
    );
    await userEvent.click(
      screen.getByRole("button", { name: "Table settings" }),
    );
    const size = screen.getByRole("menuitemcheckbox", { name: "Size" });
    expect(size).toBeChecked();
    await userEvent.click(size);
    expect(props.onToggleColumn).toHaveBeenCalledWith("size");
    // Open still, for the next one.
    expect(size).toBeInTheDocument();
  });
});

describe("ObjectsFilterBar tag filter", () => {
  // The server counts each tag over the listing without the tag choice, so
  // every option says how many objects choosing it would show.
  it("offers each tag with how many objects carry it", async () => {
    const counts = new Map([[OBJECT_FACET_TAG, new Map([["env=prod", 3]])]]);
    render(
      <ObjectsFilterBar
        {...barProps()}
        tagOptions={["env=dev", "env=prod"]}
        tagCounts={{ counts, counting: FACET_COUNTING.exact, truncated: false }}
      />,
    );
    await userEvent.click(screen.getByLabelText("Filter by tag"));
    expect(screen.getByRole("option", { name: "env: prod · 3" })).toBeTruthy();
    expect(screen.getByRole("option", { name: "env: dev · 0" })).toBeTruthy();
  });
});
