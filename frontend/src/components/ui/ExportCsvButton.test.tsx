import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@/test/utils";

import type { CsvExport, CsvFile } from "@/lib/table/csv";

const h = vi.hoisted(() => ({
  warning: vi.fn(),
  error: vi.fn(),
  save: vi.fn(),
}));
vi.mock("sonner", () => ({ toast: { warning: h.warning, error: h.error } }));
vi.mock("@/lib/saveText", () => ({ saveText: h.save }));

import {
  EXPORT_CSV_LABEL,
  EXPORT_FAILED_TITLE,
  EXPORT_PARTIAL_TITLE,
  ExportCsvButton,
  exportCountLabel,
} from "./ExportCsvButton";

const FILE: CsvFile = { text: "x", rowCount: 3, truncated: false };

function exportOf(over: Partial<CsvExport> = {}): CsvExport {
  return {
    name: "operations",
    rowCount: 3,
    more: false,
    build: async () => FILE,
    ...over,
  };
}

const button = () => screen.getByRole("button", { name: EXPORT_CSV_LABEL });

describe("ExportCsvButton", () => {
  beforeEach(() => {
    h.warning.mockReset();
    h.error.mockReset();
    h.save.mockReset();
  });
  afterEach(() => vi.restoreAllMocks());

  it("saves a whole file under the list's name, with no notice", async () => {
    render(<ExportCsvButton csv={exportOf()} />);
    fireEvent.click(button());
    await waitFor(() => expect(h.save).toHaveBeenCalledTimes(1));
    expect(h.save.mock.calls[0][1]).toMatch(/^operations-\d{8}-\d{6}\.csv$/);
    expect(h.warning).not.toHaveBeenCalled();
  });

  it("names a cut-short file partial and says so", async () => {
    render(
      <ExportCsvButton
        csv={exportOf({
          more: true,
          build: async () => ({ ...FILE, truncated: true }),
        })}
      />,
    );
    fireEvent.click(button());
    await waitFor(() => expect(h.save).toHaveBeenCalledTimes(1));
    expect(h.save.mock.calls[0][1]).toMatch(
      /^operations-partial-\d{8}-\d{6}\.csv$/,
    );
    expect(h.warning).toHaveBeenCalledWith(
      EXPORT_PARTIAL_TITLE,
      expect.objectContaining({
        description: expect.stringContaining("3 rows"),
      }),
    );
  });

  it("saves nothing and says why when the list cannot be read", async () => {
    render(
      <ExportCsvButton
        csv={exportOf({
          more: true,
          build: async () => {
            throw new Error("permission denied");
          },
        })}
      />,
    );
    fireEvent.click(button());
    await waitFor(() =>
      expect(h.error).toHaveBeenCalledWith(
        EXPORT_FAILED_TITLE,
        expect.objectContaining({
          description: expect.stringContaining("permission denied"),
        }),
      ),
    );
    expect(h.save).not.toHaveBeenCalled();
    expect(button()).toBeEnabled();
  });

  it("is busy while the pages are read, and cannot be pressed twice", async () => {
    let finish: (f: CsvFile) => void = () => {};
    const build = vi.fn(
      () => new Promise<CsvFile>((resolve) => (finish = resolve)),
    );
    render(<ExportCsvButton csv={exportOf({ more: true, build })} />);
    fireEvent.click(button());
    await waitFor(() => expect(button()).toHaveAttribute("aria-busy", "true"));
    expect(button()).toBeDisabled();
    finish(FILE);
    await waitFor(() => expect(button()).toBeEnabled());
    expect(build).toHaveBeenCalledTimes(1);
  });

  it("stops reading when the page is left mid-export", async () => {
    let seen: AbortSignal | undefined;
    const build = vi.fn(
      (signal: AbortSignal) =>
        new Promise<CsvFile>((_, reject) => {
          seen = signal;
          signal.addEventListener("abort", () => reject(signal.reason));
        }),
    );
    const { unmount } = render(
      <ExportCsvButton csv={exportOf({ more: true, build })} />,
    );
    fireEvent.click(button());
    await waitFor(() => expect(build).toHaveBeenCalled());
    unmount();
    expect(seen?.aborted).toBe(true);
    await Promise.resolve();
    expect(h.error).not.toHaveBeenCalled();
    expect(h.save).not.toHaveBeenCalled();
  });

  it("can export a list whose loaded rows the search emptied, the server holding more", () => {
    render(<ExportCsvButton csv={exportOf({ rowCount: 0, more: true })} />);
    expect(button()).toBeEnabled();
  });

  it("cannot export a whole list with no rows", () => {
    render(<ExportCsvButton csv={exportOf({ rowCount: 0 })} />);
    expect(button()).toBeDisabled();
  });
});

describe("exportCountLabel", () => {
  it.each([
    [exportOf({ rowCount: 1 }), "1 row"],
    [exportOf({ rowCount: 2 }), "2 rows"],
    [
      exportOf({ rowCount: 50, more: true }),
      "50 rows loaded, the rest read on export",
    ],
  ])("labels %#", (csv, label) => {
    expect(exportCountLabel(csv)).toBe(label);
  });
});
