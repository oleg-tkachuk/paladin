import { describe, expect, it, vi } from "vitest";

import { collectPages, type FetchedPage } from "./pages";

/** A listing of `pages`, each named by the token that asks for it. */
function listing(pages: Record<string, FetchedPage<number>>) {
  return vi.fn(async (token: string) => {
    const page = pages[token];
    if (!page) throw new Error(`no page ${token}`);
    return page;
  });
}

const signal = () => new AbortController().signal;
/** Limits that let a test's rows, not its pages, decide. */
const rowsUpTo = (rows: number) => ({ rows, pages: 100 });

describe("collectPages", () => {
  it("reads page after page until the last", async () => {
    const fetchPage = listing({
      "": { rows: [1, 2], next: "b" },
      b: { rows: [3], next: "" },
    });
    await expect(
      collectPages(fetchPage, rowsUpTo(10), signal()),
    ).resolves.toEqual({
      rows: [1, 2, 3],
      truncated: false,
    });
    expect(fetchPage.mock.calls.map(([token]) => token)).toEqual(["", "b"]);
  });

  it("is whole when the last page ends exactly at the limit", async () => {
    const fetchPage = listing({
      "": { rows: [1, 2], next: "b" },
      b: { rows: [3, 4], next: undefined },
    });
    await expect(
      collectPages(fetchPage, rowsUpTo(4), signal()),
    ).resolves.toEqual({
      rows: [1, 2, 3, 4],
      truncated: false,
    });
  });

  it("stops at the limit while the server has a next page", async () => {
    const fetchPage = listing({
      "": { rows: [1, 2], next: "b" },
      b: { rows: [3, 4], next: "c" },
    });
    await expect(
      collectPages(fetchPage, rowsUpTo(4), signal()),
    ).resolves.toEqual({
      rows: [1, 2, 3, 4],
      truncated: true,
    });
    expect(fetchPage).toHaveBeenCalledTimes(2);
  });

  it("cuts a page that runs past the limit", async () => {
    const fetchPage = listing({ "": { rows: [1, 2, 3], next: undefined } });
    await expect(
      collectPages(fetchPage, rowsUpTo(2), signal()),
    ).resolves.toEqual({
      rows: [1, 2],
      truncated: true,
    });
  });

  it("fails whole when a page in the middle fails", async () => {
    const fetchPage = listing({ "": { rows: [1], next: "missing" } });
    await expect(
      collectPages(fetchPage, rowsUpTo(10), signal()),
    ).rejects.toThrow("no page missing");
  });

  it("reads no further once cancelled", async () => {
    const controller = new AbortController();
    const fetchPage = vi.fn(async () => {
      controller.abort();
      return { rows: [1], next: "b" };
    });
    await expect(
      collectPages(fetchPage, rowsUpTo(10), controller.signal),
    ).rejects.toThrow();
    expect(fetchPage).toHaveBeenCalledTimes(1);
  });

  it("stops after the page limit, even on pages without rows", async () => {
    const fetchPage = vi.fn(async () => ({ rows: [], next: "again" }));
    await expect(
      collectPages(fetchPage, { rows: 10, pages: 3 }, signal()),
    ).resolves.toEqual({ rows: [], truncated: true });
    expect(fetchPage).toHaveBeenCalledTimes(3);
  });

  it("is whole when the last page is the page limit's", async () => {
    const fetchPage = listing({
      "": { rows: [1], next: "b" },
      b: { rows: [2], next: "" },
    });
    await expect(
      collectPages(fetchPage, { rows: 10, pages: 2 }, signal()),
    ).resolves.toEqual({ rows: [1, 2], truncated: false });
  });
});
