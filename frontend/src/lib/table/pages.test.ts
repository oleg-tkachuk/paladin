import { describe, expect, it, vi } from "vitest";

import { collectPages, type ListPage } from "./pages";

/** A listing of `pages`, each named by the token that asks for it. */
function listing(pages: Record<string, ListPage<number>>) {
  return vi.fn(async (token: string) => {
    const page = pages[token];
    if (!page) throw new Error(`no page ${token}`);
    return page;
  });
}

const signal = () => new AbortController().signal;

describe("collectPages", () => {
  it("reads page after page until the last", async () => {
    const fetchPage = listing({
      "": { rows: [1, 2], next: "b" },
      b: { rows: [3], next: "" },
    });
    await expect(collectPages(fetchPage, 10, signal())).resolves.toEqual({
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
    await expect(collectPages(fetchPage, 4, signal())).resolves.toEqual({
      rows: [1, 2, 3, 4],
      truncated: false,
    });
  });

  it("stops at the limit while the server has a next page", async () => {
    const fetchPage = listing({
      "": { rows: [1, 2], next: "b" },
      b: { rows: [3, 4], next: "c" },
    });
    await expect(collectPages(fetchPage, 4, signal())).resolves.toEqual({
      rows: [1, 2, 3, 4],
      truncated: true,
    });
    expect(fetchPage).toHaveBeenCalledTimes(2);
  });

  it("cuts a page that runs past the limit", async () => {
    const fetchPage = listing({ "": { rows: [1, 2, 3], next: undefined } });
    await expect(collectPages(fetchPage, 2, signal())).resolves.toEqual({
      rows: [1, 2],
      truncated: true,
    });
  });

  it("fails whole when a page in the middle fails", async () => {
    const fetchPage = listing({ "": { rows: [1], next: "missing" } });
    await expect(collectPages(fetchPage, 10, signal())).rejects.toThrow(
      "no page missing",
    );
  });

  it("reads no further once cancelled", async () => {
    const controller = new AbortController();
    const fetchPage = vi.fn(async () => {
      controller.abort();
      return { rows: [1], next: "b" };
    });
    await expect(
      collectPages(fetchPage, 10, controller.signal),
    ).rejects.toThrow();
    expect(fetchPage).toHaveBeenCalledTimes(1);
  });
});
