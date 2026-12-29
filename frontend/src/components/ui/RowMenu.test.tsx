import { readFileSync, readdirSync } from "node:fs";
import { join } from "node:path";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { DropdownMenuItem } from "@/components/ui/dropdown-menu";
import { render, screen } from "@/test/utils";

import { RowMenu } from "./RowMenu";

describe("RowMenu", () => {
  it("opens by its name and is worked by the arrow keys", async () => {
    const onEdit = vi.fn();
    render(
      <RowMenu label="Actions for invoices">
        <DropdownMenuItem>Open</DropdownMenuItem>
        <DropdownMenuItem onSelect={onEdit}>Edit</DropdownMenuItem>
      </RowMenu>,
    );
    screen.getByRole("button", { name: "Actions for invoices" }).focus();
    await userEvent.keyboard("{Enter}{ArrowDown}{Enter}");
    expect(onEdit).toHaveBeenCalledOnce();
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();
  });

  it("stays shut while an action runs", () => {
    render(
      <RowMenu label="Actions for invoices" busy>
        <DropdownMenuItem>Open</DropdownMenuItem>
      </RowMenu>,
    );
    expect(
      screen.getByRole("button", { name: "Actions for invoices" }),
    ).toBeDisabled();
  });
});

const SRC = join(__dirname, "..", "..");
const sources = readdirSync(SRC, { recursive: true, encoding: "utf8" })
  .filter((f) => f.endsWith(".tsx") && !f.endsWith(".test.tsx"))
  .map((file) => ({ file, text: readFileSync(join(SRC, file), "utf8") }));

/** Every `actions={…}` in a source, to its closing brace. */
function actionBlocks(text: string): string[] {
  return [...text.matchAll(/\bactions=\{/g)].map((m) => {
    let depth = 0;
    let end = m.index + m[0].length - 1;
    do {
      if (text[end] === "{") depth++;
      if (text[end] === "}") depth--;
      end++;
    } while (depth > 0 && end < text.length);
    return text.slice(m.index, end);
  });
}

describe("one look for a page's controls", () => {
  // The kebab was drawn upright on some pages and lying on others, by two
  // menus of which one ignored the arrow keys.
  it("draws the ⋯ of a row through RowMenu alone", () => {
    const own = new Set([
      join("components", "ui", "RowMenu.tsx"),
      // Its own small button in the sidebar's heading, and a node of a graph.
      join("components", "layout", "ResourceLinks.tsx"),
      join("components", "features", "topology", "TopologyGraph.tsx"),
    ]);
    expect(
      sources
        .filter(
          ({ file, text }) =>
            !own.has(file) && /Ellipsis(Horizontal|Vertical)Icon/.test(text),
        )
        .map(({ file }) => file),
    ).toEqual([]);
  });

  // The main action was 32px beside a 36px search, filters and refresh.
  it("keeps the actions of a header or a toolbar at one height", () => {
    expect(
      sources
        .filter(({ text }) =>
          actionBlocks(text).some((b) => /size="(sm|xs|icon-sm)"/.test(b)),
        )
        .map(({ file }) => file),
    ).toEqual([]);
  });
});
