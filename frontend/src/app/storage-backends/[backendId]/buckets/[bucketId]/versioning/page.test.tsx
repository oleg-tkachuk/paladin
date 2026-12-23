import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@/test/utils";
import userEvent from "@testing-library/user-event";

import type { Bucket } from "@/gen/paladin/admin/v1/types_pb";

const h = vi.hoisted(() => ({
  setVersioning: vi.fn(),
  setBucket: vi.fn(),
  notify: vi.fn(),
}));
vi.mock("@/lib/connect/client", () => ({
  bucketClient: { setVersioning: h.setVersioning },
}));
vi.mock("@/components/ui/Notification", () => ({
  useNotification: () => ({ showNotification: h.notify }),
}));

let bucket: Bucket;
vi.mock("../bucket-context", () => ({
  useBucket: () => ({
    bucket,
    setBucket: h.setBucket,
    refetch: vi.fn(),
    owner: null,
    changesBlocked: null,
  }),
}));

import BucketVersioningPage from "./page";
import { VERSIONING_STORAGE_WARNING } from "./copy";

const baseBucket = (enabled: boolean): Bucket =>
  ({
    $typeName: "paladin.admin.v1.Bucket",
    name: "storageBackends/b1/buckets/bkt",
    resourceVersion: "3",
    versioning: { enabled, keepDeletesForever: false },
  }) as unknown as Bucket;

describe("BucketVersioningPage", () => {
  beforeEach(() => {
    h.setVersioning.mockReset().mockResolvedValue(baseBucket(true));
    h.setBucket.mockReset();
    h.notify.mockReset();
  });

  it("says nothing of storage growth while versioning is off", () => {
    bucket = baseBucket(false);
    render(<BucketVersioningPage />);
    expect(screen.queryByText(VERSIONING_STORAGE_WARNING)).toBeNull();
  });

  it("warns that usage grows as soon as versioning is switched on", async () => {
    bucket = baseBucket(false);
    render(<BucketVersioningPage />);
    await userEvent.click(
      screen.getByRole("switch", { name: /Enable versioning/ }),
    );
    expect(screen.getByRole("note")).toHaveTextContent(
      VERSIONING_STORAGE_WARNING,
    );
    await userEvent.click(screen.getByRole("button", { name: /save/i }));
    await waitFor(() =>
      expect(h.setVersioning).toHaveBeenCalledWith({
        name: "storageBackends/b1/buckets/bkt",
        resourceVersion: "3",
        versioning: { enabled: true, keepDeletesForever: false },
      }),
    );
  });

  it("keeps the warning on a bucket whose versioning is on", () => {
    bucket = baseBucket(true);
    render(<BucketVersioningPage />);
    expect(screen.getByText(VERSIONING_STORAGE_WARNING)).toBeInTheDocument();
  });
});
