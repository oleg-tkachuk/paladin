import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, typeToConfirm, waitFor, within } from "@/test/utils";
import userEvent from "@testing-library/user-event";

const h = vi.hoisted(() => ({
  showNotification: vi.fn(),
  listCollections: vi.fn(),
}));
vi.mock("@/lib/connect/client", () => ({
  collectionClient: { listCollections: h.listCollections },
}));
vi.mock("@/components/ui/Notification", () => ({
  useNotification: () => ({ showNotification: h.showNotification }),
}));

import { BucketDeleteDialog } from "./BucketDeleteDialog";
import type { Bucket } from "@/gen/paladin/admin/v1/types_pb";

const BUCKET = {
  backendId: "primary",
  bucketId: "paladin-a",
  resourceVersion: "7",
  createdOnBackend: true,
} as Bucket;

function dialog(
  deleteBucket = vi.fn().mockResolvedValue(undefined),
  target: Bucket = BUCKET,
) {
  const onClose = vi.fn();
  render(
    <BucketDeleteDialog
      target={target}
      onClose={onClose}
      deleteBucket={deleteBucket}
    />,
  );
  return { deleteBucket, onClose };
}

beforeEach(() => {
  h.showNotification.mockReset();
  h.listCollections.mockReset().mockResolvedValue({ collections: [] });
});

describe("BucketDeleteDialog", () => {
  // No trash, and the S3 bucket may go too: the name is typed first.
  it("holds the delete until the bucket's name is typed", async () => {
    const { deleteBucket } = dialog();
    const button = screen.getByRole("button", { name: "Delete bucket" });
    expect(button).toBeDisabled();
    await typeToConfirm("paladin-a");
    expect(button).toBeEnabled();
    expect(deleteBucket).not.toHaveBeenCalled();
  });

  it("deletes the record only, at the bucket's version, and closes", async () => {
    const { deleteBucket, onClose } = dialog();
    await typeToConfirm("paladin-a");
    await userEvent.click(
      screen.getByRole("button", { name: "Delete bucket" }),
    );
    expect(deleteBucket).toHaveBeenCalledWith(
      "primary",
      "paladin-a",
      "7",
      false,
    );
    await waitFor(() => expect(onClose).toHaveBeenCalled());
  });

  it("deletes the S3 bucket too when asked", async () => {
    const { deleteBucket } = dialog();
    await userEvent.click(
      screen.getByRole("checkbox", { name: /physical S3 bucket/ }),
    );
    await typeToConfirm("paladin-a");
    await userEvent.click(
      screen.getByRole("button", { name: "Delete bucket" }),
    );
    expect(deleteBucket).toHaveBeenCalledWith(
      "primary",
      "paladin-a",
      "7",
      true,
    );
  });

  it("stays open on a refusal and says why, the typed name kept", async () => {
    const { onClose } = dialog(
      vi.fn().mockRejectedValue(new Error("collections still bound")),
    );
    await typeToConfirm("paladin-a");
    await userEvent.click(
      screen.getByRole("button", { name: "Delete bucket" }),
    );
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "collections still bound",
    );
    expect(screen.getByRole("textbox")).toHaveValue("paladin-a");
    expect(onClose).not.toHaveBeenCalled();
    expect(h.showNotification).not.toHaveBeenCalled();
  });

  // The server refuses it, so no name is asked for first.
  it("names the collections that hold the bucket, and holds the delete", async () => {
    h.listCollections.mockResolvedValue({
      collections: [{ collection: "docs" }, { collection: "media" }],
    });
    dialog();
    expect(
      await screen.findByText("This bucket cannot be deleted yet"),
    ).toBeInTheDocument();
    expect(h.listCollections.mock.calls[0][0]).toMatchObject({
      bucket: "storageBackends/primary/buckets/paladin-a",
    });
    const list = screen.getByRole("list", {
      name: "2 collections bound to it",
    });
    expect(within(list).getAllByRole("listitem")).toHaveLength(2);
    expect(
      screen.getByRole("button", { name: "Delete bucket" }),
    ).toBeDisabled();
    expect(screen.queryByRole("textbox")).toBeNull();
  });

  // Unknown is not empty: the server decides, and the reason is on screen.
  it("says when the collections could not be read, and still allows the delete", async () => {
    h.listCollections.mockRejectedValue(new Error("permission denied"));
    dialog();
    expect(
      await screen.findByText(/could not be read: permission denied/),
    ).toBeInTheDocument();
    await typeToConfirm("paladin-a");
    expect(screen.getByRole("button", { name: "Delete bucket" })).toBeEnabled();
  });

  it("says the way back when the S3 bucket is kept", () => {
    dialog();
    expect(screen.getByRole("note")).toHaveTextContent(
      "you can register it again; its grants and settings are not kept",
    );
  });

  // An adopted bucket holds data Paladin never wrote; the server refuses to
  // delete it on the backend, so the dialog does not offer to.
  it("does not offer to delete a bucket Paladin did not create", async () => {
    const { deleteBucket } = dialog(undefined, {
      ...BUCKET,
      createdOnBackend: false,
    } as Bucket);
    const remote = screen.getByRole("checkbox", { name: /physical S3 bucket/ });
    expect(remote).toBeDisabled();
    expect(
      screen.getByText(/Paladin did not create this bucket/),
    ).toBeInTheDocument();
    await typeToConfirm("paladin-a");
    await userEvent.click(
      screen.getByRole("button", { name: "Delete bucket" }),
    );
    expect(deleteBucket).toHaveBeenCalledWith(
      "primary",
      "paladin-a",
      "7",
      false,
    );
  });

  it("warns that a bucket has no trash, and deletes nothing on cancel", async () => {
    const { deleteBucket, onClose } = dialog();
    expect(screen.getByRole("note")).toHaveTextContent(/no trash/);
    await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(onClose).toHaveBeenCalled();
    expect(deleteBucket).not.toHaveBeenCalled();
  });
});
