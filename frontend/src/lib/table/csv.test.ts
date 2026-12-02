import { describe, expect, it, vi } from "vitest";

import {
  csvExport,
  csvField,
  pagedCsvExport,
  csvFileName,
  neutraliseFormula,
  scopedListName,
  toCsv,
  type CsvColumn,
} from "./csv";

describe("neutraliseFormula", () => {
  it.each([
    ["=SUM(A1:A2)", "'=SUM(A1:A2)"],
    ["+1", "'+1"],
    ["-1", "'-1"],
    ["@cmd", "'@cmd"],
    ["\tx", "'\tx"],
    ["\rx", "'\rx"],
    ["\nx", "'\nx"],
    ["\vx", "'\vx"],
    ["\fx", "'\fx"],
    ["|cmd", "'|cmd"],
    ["%x", "'%x"],
    // A spreadsheet strips what leads a value before it evaluates it, so
    // the lead is looked for past blanks, controls, NBSP and a BOM; the
    // guard still goes before the text as it was.
    [" =1+1", "' =1+1"],
    ["   +1", "'   +1"],
    ["\u00A0=1", "'\u00A0=1"],
    ["\uFEFF=1", "'\uFEFF=1"],
    ["\u0000@x", "'\u0000@x"],
    ["\u001F-1", "'\u001F-1"],
    [" \t\u00A0\uFEFF%x", "' \t\u00A0\uFEFF%x"],
  ])("guards %j", (text, want) => {
    expect(neutraliseFormula(text)).toBe(want);
  });

  it.each(["plain", "", "a=b", "1-2", " x=1", "\u00A0x", "'already"])(
    "leaves %j as it is",
    (text) => {
      expect(neutraliseFormula(text)).toBe(text);
    },
  );
});

describe("csvField", () => {
  it.each([
    ["plain", '"plain"'],
    ["", '""'],
    ["a,b", '"a,b"'],
    // Quoted whatever it holds, so a reader splitting on ; or a tab still
    // reads one cell.
    ["a;b", '"a;b"'],
    ["a\tb", '"a\tb"'],
    ['say "hi"', '"say ""hi"""'],
    ["two\nlines", '"two\nlines"'],
    ["cr\rlf", '"cr\rlf"'],
    ["ünïcödé", '"ünïcödé"'],
  ])("writes %j as %j", (text, want) => {
    expect(csvField(text)).toBe(want);
  });

  // The guard goes inside the quotes, so the field still parses as one.
  it("neutralises before it quotes", () => {
    expect(csvField("=1,2")).toBe(`"'=1,2"`);
    expect(csvField('-"x"')).toBe(`"'-""x"""`);
    expect(csvField(" =1;2")).toBe(`"' =1;2"`);
  });
});

type Row = { name: string; size: number };
const COLUMNS: CsvColumn<Row>[] = [
  { header: "Name", text: (r) => r.name },
  { header: "Size, bytes", text: (r) => String(r.size) },
];

describe("toCsv", () => {
  it("writes the header, then each row in the order given, CRLF-ended", () => {
    const rows = [
      { name: "b", size: 2 },
      { name: "a", size: 1 },
    ];
    expect(toCsv(COLUMNS, rows)).toBe(
      '"Name","Size, bytes"\r\n"b","2"\r\n"a","1"\r\n',
    );
  });

  it("writes the header alone for no rows", () => {
    expect(toCsv(COLUMNS, [])).toBe('"Name","Size, bytes"\r\n');
  });

  it("guards a negative number as it guards any leading minus", () => {
    expect(toCsv(COLUMNS, [{ name: "x", size: -3 }])).toContain(
      `"x","'-3"\r\n`,
    );
  });
});

describe("csvFileName", () => {
  const at = new Date(2026, 10, 4, 9, 5, 7);

  it("names the list and the local time, to the second", () => {
    expect(csvFileName("users", at)).toBe("users-20261104-090507.csv");
  });

  it("keeps only letters, digits and dashes", () => {
    expect(csvFileName("M2M tokens / acme", at)).toBe(
      "m2m-tokens-acme-20261104-090507.csv",
    );
  });

  it("names a list within a resource after both", () => {
    expect(csvFileName(scopedListName("acme", "buckets"), at)).toBe(
      "acme-buckets-20261104-090507.csv",
    );
  });

  it("falls back when nothing of the name is left", () => {
    expect(csvFileName("///", at)).toBe("export-20261104-090507.csv");
  });

  it("marks a file the limit cut short", () => {
    expect(csvFileName("operations", at, true)).toBe(
      "operations-partial-20261104-090507.csv",
    );
  });
});

describe("csvExport", () => {
  it("counts the rows and builds the text only when asked", async () => {
    let reads = 0;
    const counted: CsvColumn<Row>[] = [
      {
        header: "Name",
        text: (r) => {
          reads += 1;
          return r.name;
        },
      },
    ];
    const ex = csvExport("users", counted, [{ name: "a", size: 1 }]);
    expect(ex).toMatchObject({ name: "users", rowCount: 1, more: false });
    expect(reads).toBe(0);
    await expect(ex.build(new AbortController().signal)).resolves.toEqual({
      text: '"Name"\r\n"a"\r\n',
      rowCount: 1,
      truncated: false,
    });
    expect(reads).toBe(1);
  });
});

describe("pagedCsvExport", () => {
  const NAME: CsvColumn<Row>[] = [{ header: "Name", text: (r) => r.name }];
  const row = (name: string): Row => ({ name, size: 0 });
  const signal = () => new AbortController().signal;

  it("writes the rows shown, reading nothing, when every page is loaded", async () => {
    const fetchPage = vi.fn();
    const ex = pagedCsvExport({
      name: "operations",
      columns: NAME,
      shown: [row("a")],
      more: false,
      fetchPage,
      view: (rows) => rows,
    });
    expect(ex).toMatchObject({ rowCount: 1, more: false });
    await expect(ex.build(signal())).resolves.toMatchObject({
      text: '"Name"\r\n"a"\r\n',
      truncated: false,
    });
    expect(fetchPage).not.toHaveBeenCalled();
  });

  it("reads every page and shows them as the list does", async () => {
    const pages: Record<string, { rows: Row[]; next: string | undefined }> = {
      "": { rows: [row("apple"), row("pear")], next: "p2" },
      p2: { rows: [row("apricot")], next: undefined },
    };
    const ex = pagedCsvExport({
      name: "operations",
      columns: NAME,
      shown: [row("apple")],
      more: true,
      fetchPage: async (token) => pages[token],
      // A search for "ap", sorted descending.
      view: (rows) =>
        rows
          .filter((r) => r.name.startsWith("ap"))
          .sort((a, b) => b.name.localeCompare(a.name)),
    });
    expect(ex).toMatchObject({ rowCount: 1, more: true });
    await expect(ex.build(signal())).resolves.toEqual({
      text: '"Name"\r\n"apricot"\r\n"apple"\r\n',
      rowCount: 2,
      truncated: false,
    });
  });

  it("says the file is partial when the limit stopped the walk", async () => {
    const ex = pagedCsvExport({
      name: "operations",
      columns: NAME,
      shown: [],
      more: true,
      fetchPage: async () => ({ rows: [row("a"), row("b")], next: "more" }),
      view: (rows) => rows,
      limits: { rows: 2, pages: 10 },
    });
    await expect(ex.build(signal())).resolves.toMatchObject({
      rowCount: 2,
      truncated: true,
    });
  });
});
