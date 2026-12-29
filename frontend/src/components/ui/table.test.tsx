import { describe, expect, it } from "vitest";

import { render, screen, waitFor } from "@/test/utils";
import { TOOLBAR_HEIGHT_VAR } from "@/lib/ui/states";
import {
  LINKED_ROW_ATTR,
  NUMERIC_ATTR,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "./table";

function Listing({ rows }: { rows: string[] }) {
  return (
    <Table>
      <TableHeader>
        <TableRow>
          <TableHead>Name</TableHead>
          <TableHead>Size</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {rows.map((r) => (
          <TableRow key={r}>
            <TableCell>{r}</TableCell>
            <TableCell>1 KB</TableCell>
          </TableRow>
        ))}
      </TableBody>
    </Table>
  );
}

// At phone width a row is a card of "column: value"; the cells carry the
// column's name for it, rows added later included.
describe("Table cell labels", () => {
  it("names every cell by its column, and the rows that arrive later", async () => {
    const { rerender } = render(<Listing rows={["a.txt"]} />);
    expect(screen.getByText("a.txt")).toHaveAttribute("data-label", "Name");
    rerender(<Listing rows={["a.txt", "b.txt"]} />);
    await waitFor(() =>
      expect(screen.getByText("b.txt")).toHaveAttribute("data-label", "Name"),
    );
    expect(screen.getAllByText("1 KB")[1]).toHaveAttribute(
      "data-label",
      "Size",
    );
  });
});

describe("TableRow linked", () => {
  // Tailwind sees only literal class text, so the highlight names the
  // attribute itself; this holds it to the constant the hook sets.
  it("highlights the row carrying the linked attribute", () => {
    render(
      <table>
        <tbody>
          <TableRow {...{ [LINKED_ROW_ATTR]: true }}>
            <td>r</td>
          </TableRow>
        </tbody>
      </table>,
    );
    const row = screen.getByRole("row");
    expect(row).toHaveAttribute(LINKED_ROW_ATTR);
    expect(row.className).toContain(`${LINKED_ROW_ATTR}:bg-primary`);
  });
});

describe("numeric cells", () => {
  it("aligns a column of figures, head and cells alike", () => {
    render(
      <table>
        <thead>
          <tr>
            <TableHead numeric>Size</TableHead>
            <TableHead>Name</TableHead>
          </tr>
        </thead>
        <tbody>
          <tr>
            <TableCell numeric>12</TableCell>
            <TableCell>a</TableCell>
          </tr>
        </tbody>
      </table>,
    );
    for (const el of [
      screen.getByRole("columnheader", { name: "Size" }),
      screen.getByRole("cell", { name: "12" }),
    ]) {
      expect(el).toHaveClass("text-right", "tabular-nums");
      expect(el).toHaveAttribute(NUMERIC_ATTR);
    }
    expect(screen.getByRole("cell", { name: "a" })).not.toHaveClass(
      "text-right",
    );
    expect(
      screen.getByRole("columnheader", { name: "Name" }),
    ).not.toHaveAttribute(NUMERIC_ATTR);
  });
});

describe("Table stickyHead", () => {
  it("keeps the head below the toolbar, and stops scrolling sideways for it", () => {
    render(<Table stickyHead aria-label="t" />);
    const table = screen.getByRole("table");
    // Tailwind sees only literal class text; this holds it to the constant.
    expect(table.className).toContain(`var(${TOOLBAR_HEIGHT_VAR},0px)`);
    expect(table.parentElement).toHaveClass("lg:overflow-x-clip");
  });

  it("leaves other tables to scroll", () => {
    render(<Table aria-label="t" />);
    expect(screen.getByRole("table").parentElement).not.toHaveClass(
      "lg:overflow-x-clip",
    );
  });
});

// `w-full max-w-0` lets one column give way in a table. On a phone's card the
// cell is a flex row, and max-w-0 there leaves its value no width at all.
describe("a column that gives way", () => {
  it("keeps its width on a phone's card, or is hidden there", () => {
    const sources = import.meta.glob("/src/**/*.tsx", {
      query: "?raw",
      import: "default",
      eager: true,
    }) as Record<string, string>;
    const collapsed = Object.entries(sources).flatMap(([file, text]) =>
      file.endsWith(".test.tsx")
        ? []
        : [...text.matchAll(/"([^"\n]*(?<![:\w-])max-w-0[^"\n]*)"/g)]
            .filter(([, classes]) => !classes.split(" ").includes("hidden"))
            .map(([, classes]) => `${file}: ${classes}`),
    );
    expect(collapsed).toEqual([]);
  });
});
