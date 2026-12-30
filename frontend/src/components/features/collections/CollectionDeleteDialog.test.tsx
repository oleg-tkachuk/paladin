import { beforeEach, describe, expect, it, vi } from "vitest";
import { Code, ConnectError } from "@connectrpc/connect";
import { create } from "@bufbuild/protobuf";
import { render, screen, typeToConfirm, waitFor } from "@/test/utils";
import userEvent from "@testing-library/user-event";

import type { Collection } from "@/gen/paladin/admin/v1/types_pb";
import { ErrorInfoSchema } from "@/gen/google/rpc/error_details_pb";
import { PALADIN_ERROR_DOMAIN } from "@/hooks/errorContract";

const h = vi.hoisted(() => ({ listObjects: vi.fn() }));
vi.mock("@/lib/connect/client", () => ({
  objectClient: { listObjects: h.listObjects },
}));

import { CollectionDeleteDialog } from "./CollectionDeleteDialog";

/** A first page's counts by state, as ListObjects gives them. */
const counts = (states: Record<string, bigint>) => ({
  objects: [],
  facetCounts: Object.entries(states).map(([value, count]) => ({
    facet: "state",
    value,
    count,
  })),
});

beforeEach(() => {
  h.listObjects.mockReset().mockResolvedValue(counts({}));
});

const COLLECTION = {
  tenantId: "t-1",
  collection: "invoices",
  resourceVersion: "4",
} as Collection;

function dialog(
  target: Collection | null = COLLECTION,
  onConfirm = vi.fn().mockResolvedValue(undefined),
) {
  const onClose = vi.fn();
  render(
    <CollectionDeleteDialog
      target={target}
      onClose={onClose}
      onConfirm={onConfirm}
    />,
  );
  return { onClose, onConfirm };
}

describe("CollectionDeleteDialog", () => {
  it("is closed without a target", () => {
    dialog(null);
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
  });

  // A trashed object still blocks the delete (objects.collection_id is
  // RESTRICT); the copy used to speak of live objects only.
  it("names the collection, the trashed-object refusal and the missing trash", () => {
    dialog();
    const confirm = screen.getByRole("alertdialog");
    expect(confirm).toHaveTextContent("invoices");
    expect(confirm).toHaveTextContent(/those in its trash included/);
    expect(screen.getByRole("note")).toHaveTextContent(/no trash/);
  });

  it("deletes only once confirmed with the Collection's name", async () => {
    const { onConfirm, onClose } = dialog();
    expect(
      screen.getByRole("button", { name: "Delete collection" }),
    ).toBeDisabled();
    expect(onConfirm).not.toHaveBeenCalled();
    await typeToConfirm("invoices");
    await userEvent.click(
      screen.getByRole("button", { name: "Delete collection" }),
    );
    await waitFor(() => expect(onClose).toHaveBeenCalled());
    expect(onConfirm).toHaveBeenCalledOnce();
  });

  it("does nothing on cancel", async () => {
    const { onConfirm, onClose } = dialog();
    await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(onClose).toHaveBeenCalledOnce();
    expect(onConfirm).not.toHaveBeenCalled();
  });

  it("says what holds the collection and leads to its trash, asking no name", async () => {
    h.listObjects.mockResolvedValue(
      counts({ OBJECT_STATE_AVAILABLE: 2n, OBJECT_STATE_DELETED: 1n }),
    );
    dialog();
    expect(
      await screen.findByText("This collection cannot be deleted yet"),
    ).toBeInTheDocument();
    expect(screen.getByRole("alertdialog")).toHaveTextContent(
      "It holds 2 objects and 1 object in its trash.",
    );
    expect(h.listObjects.mock.calls[0][0]).toMatchObject({
      parent: "tenants/t-1/collections/invoices",
      countFacets: true,
    });
    expect(
      screen.getByRole("button", { name: "Delete collection" }),
    ).toBeDisabled();
    expect(screen.queryByRole("textbox")).toBeNull();
    expect(
      screen.getByRole("link", { name: "Open its trash" }),
    ).toHaveAttribute("href", "/tenants/t-1/collections/invoices/trash");
  });

  // Objects without counts are a policy hiding them, not an empty collection.
  it.each([
    ["a failed read", () => h.listObjects.mockRejectedValue(new Error("no"))],
    [
      "a read without counts",
      () => h.listObjects.mockResolvedValue({ objects: [{}], facetCounts: [] }),
    ],
  ])("says the count is unknown after %s", async (_, answer) => {
    answer();
    dialog();
    expect(await screen.findByText(/could not be counted/)).toBeInTheDocument();
    await typeToConfirm("invoices");
    expect(
      screen.getByRole("button", { name: "Delete collection" }),
    ).toBeEnabled();
  });

  it("keeps a refusal in the dialog and offers the trash that holds it", async () => {
    const refused = new ConnectError(
      "collection still holds 1 object in its trash",
      Code.FailedPrecondition,
      undefined,
      [
        {
          desc: ErrorInfoSchema,
          value: create(ErrorInfoSchema, {
            domain: PALADIN_ERROR_DOMAIN,
            reason: "ERROR_REASON_COLLECTION_NOT_EMPTY",
            metadata: { live_objects: "0", trashed_objects: "1" },
          }),
        },
      ],
    );
    const { onClose } = dialog(COLLECTION, vi.fn().mockRejectedValue(refused));
    await typeToConfirm("invoices");
    await userEvent.click(
      screen.getByRole("button", { name: "Delete collection" }),
    );
    expect(await screen.findByRole("alert")).toHaveTextContent(
      /1 object in its trash/,
    );
    expect(screen.getByRole("link", { name: "Open its trash" })).toBeVisible();
    expect(onClose).not.toHaveBeenCalled();
  });
});
