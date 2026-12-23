import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

// A failed Collection read left the picker holding only "New Collection" and
// the dropzone locked, which nudged the operator to create a Collection that
// may already exist.
const h = vi.hoisted(() => ({
  collections: [] as Array<Record<string, unknown>>,
  error: null as string | null,
  fetchAllCollections: vi.fn(() => Promise.resolve({ collections: [] })),
  uploadFile: vi.fn(),
}));

vi.mock("next/navigation", async (importOriginal) => ({
  ...(await importOriginal<typeof import("next/navigation")>()),
  useRouter: () => ({ push: vi.fn() }),
}));
vi.mock("@/components/layout/PageHeader", () => ({ PageHeader: () => null }));
vi.mock("@/hooks/useUpload", () => ({
  useUpload: () => ({
    queue: [],
    uploadFile: h.uploadFile,
    clearQueue: vi.fn(),
  }),
}));
vi.mock("@/hooks/useCollections", () => ({
  useCollections: () => ({
    collections: h.collections,
    error: h.error,
    refetch: h.fetchAllCollections,
  }),
}));

import UploadPage from "./page";
import { REPLACE_EXISTING_HELP } from "@/components/features/upload/copy";

beforeEach(() => {
  h.error = null;
  h.collections = [];
  h.uploadFile.mockClear();
  h.fetchAllCollections.mockClear();
});

describe("UploadPage destination", () => {
  it("says the Collection list failed, and retries it", async () => {
    h.error = "unavailable: upstream";
    render(<UploadPage />);
    expect(screen.getByRole("alert")).toHaveTextContent(
      /Collections could not be loaded/,
    );
    h.fetchAllCollections.mockClear();
    await userEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(h.fetchAllCollections).toHaveBeenCalledOnce();
  });

  it("raises nothing when the list loaded", () => {
    render(<UploadPage />);
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });
});

describe("UploadPage replace existing", () => {
  const pick = async (file: File) => {
    const input =
      document.querySelector<HTMLInputElement>('input[type="file"]')!;
    await userEvent.upload(input, file);
  };

  it.each([
    ["off by default", false],
    ["on once ticked", true],
  ])("passes the option %s", async (_, tick) => {
    h.collections = [{ collection: "docs", displayName: "Docs" }];
    render(<UploadPage />);
    expect(screen.getByText(REPLACE_EXISTING_HELP)).toBeInTheDocument();
    if (tick) {
      await userEvent.click(
        screen.getByRole("checkbox", { name: "Replace existing" }),
      );
    }
    const file = new File(["x"], "a.txt");
    await pick(file);
    expect(h.uploadFile).toHaveBeenCalledWith(file, "docs", {}, "", {
      replaceExisting: tick,
    });
  });
});
