import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor, typeToConfirm } from "@/test/utils";
import userEvent from "@testing-library/user-event";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";

const h = vi.hoisted(() => ({
  revoke: vi.fn(),
  get: vi.fn(),
  showNotification: vi.fn(),
}));
vi.mock("@/lib/connect/client", () => ({
  capabilityClient: { revokeCapability: h.revoke, getCapability: h.get },
}));
vi.mock("@/components/ui/Notification", () => ({
  useNotification: () => ({ showNotification: h.showNotification }),
}));

import {
  CapabilityDisposition,
  type Capability,
} from "@/gen/paladin/admin/v1/capability_service_pb";
import { useQuery } from "@tanstack/react-query";
import { capabilityDetailQuery } from "@/lib/queries/details";
import { RevokeCapabilityDialog } from "./RevokeCapabilityDialog";

const CAP = { id: "0f6c1d2e-0000-4000-8000-000000000001" } as Capability;

const OTHER = { id: "0f6c1d2e-0000-4000-8000-000000000002" } as Capability;

function open(caps: readonly Capability[] = [CAP]) {
  const onClose = vi.fn();
  const onRevoked = vi.fn();
  render(
    <RevokeCapabilityDialog
      caps={caps}
      onClose={onClose}
      onRevoked={onRevoked}
    />,
  );
  return { onClose, onRevoked };
}

describe("RevokeCapabilityDialog", () => {
  beforeEach(() => {
    h.revoke.mockReset();
    h.revoke.mockResolvedValue({});
    h.showNotification.mockReset();
  });

  // Descendants stop verifying whether or not the revoke cascades: the
  // verifier walks the chain. The dialog must not suggest otherwise.
  it("warns that the delegations under it stop too, and that it is final", () => {
    open();
    const note = screen.getByRole("note");
    expect(note).toHaveTextContent(
      /Every delegation issued under it stops too/,
    );
    expect(note).toHaveTextContent(/cannot be undone/);
    expect(
      screen.getByRole("checkbox", { name: /audit trail/ }),
    ).not.toBeChecked();
  });

  it("revokes only once confirmed, with the reason and the cascade", async () => {
    const { onRevoked } = open();
    await userEvent.type(screen.getByLabelText(/Reason/), " leaked ");
    await userEvent.click(
      screen.getByRole("checkbox", { name: /audit trail/ }),
    );
    expect(h.revoke).not.toHaveBeenCalled();
    await typeToConfirm("revoke");
    await userEvent.click(screen.getByRole("button", { name: "Revoke" }));
    await waitFor(() =>
      expect(h.revoke).toHaveBeenCalledWith({
        id: CAP.id,
        reason: "leaked",
        cascadeChildren: true,
      }),
    );
    expect(onRevoked).toHaveBeenCalledOnce();
  });

  it("stays open on a refusal, with why and the typed reason", async () => {
    h.revoke.mockRejectedValue(new Error("permission denied"));
    const { onClose, onRevoked } = open();
    await userEvent.type(screen.getByLabelText(/Reason/), "leaked");
    await typeToConfirm("revoke");
    await userEvent.click(screen.getByRole("button", { name: "Revoke" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "permission denied",
    );
    expect(screen.getByLabelText(/Reason/)).toHaveValue("leaked");
    expect(onClose).not.toHaveBeenCalled();
    expect(onRevoked).not.toHaveBeenCalled();
  });

  it("revokes a selection with one confirmation that counts and names it", async () => {
    const { onRevoked } = open([CAP, OTHER]);
    const dialog = screen.getByRole("alertdialog", {
      name: "Revoke 2 capabilities?",
    });
    expect(dialog).toHaveTextContent(OTHER.id);
    await typeToConfirm("revoke");
    await userEvent.click(screen.getByRole("button", { name: "Revoke" }));
    await waitFor(() => expect(h.revoke).toHaveBeenCalledTimes(2));
    await waitFor(() => expect(onRevoked).toHaveBeenCalledOnce());
    expect(h.showNotification).toHaveBeenCalledOnce();
  });

  it("says how many of a selection were revoked before a refusal", async () => {
    h.revoke
      .mockResolvedValueOnce({})
      .mockRejectedValueOnce(new Error("permission denied"));
    const { onClose, onRevoked } = open([CAP, OTHER]);
    await typeToConfirm("revoke");
    await userEvent.click(screen.getByRole("button", { name: "Revoke" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "1 of 2 revoked, then: permission denied",
    );
    expect(onClose).not.toHaveBeenCalled();
    // The list still reads again: one of them did stop.
    expect(onRevoked).toHaveBeenCalledOnce();
  });

  it("says a revoke of an ended one only records it", () => {
    open([{ ...CAP, disposition: CapabilityDisposition.EXPIRED }]);
    expect(
      screen.getByRole("alertdialog", {
        name: "Record this capability as revoked?",
      }),
    ).toHaveTextContent(/nothing stops/);
  });

  it("revokes nothing on cancel", async () => {
    const { onClose } = open();
    await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(onClose).toHaveBeenCalled();
    expect(h.revoke).not.toHaveBeenCalled();
  });

  // A second revoke keeps the first entry: the dialog says it was revoked
  // already, and when, rather than claim it revoked anything.
  it("says a capability was revoked already, and when", async () => {
    h.revoke.mockResolvedValue({
      alreadyRevoked: true,
      revocation: {
        revokedAt: timestampFromDate(new Date("2026-10-21T13:57:25Z")),
      },
    });
    open();
    await typeToConfirm("revoke");
    await userEvent.click(screen.getByRole("button", { name: "Revoke" }));
    await waitFor(() =>
      expect(h.showNotification).toHaveBeenCalledWith(
        expect.objectContaining({
          type: "info",
          title: "Already revoked",
          message: expect.stringContaining("that revocation stands"),
        }),
      ),
    );
  });

  // A first revoke of one already stopped writes its entry but stops
  // nothing new: through a revoked ancestor, or by expiring.
  it.each([
    [CapabilityDisposition.REVOKED, "revoked ancestor"],
    [CapabilityDisposition.EXPIRED, "already expired"],
  ])(
    "says a revoke of one already stopped (%s) stopped nothing new",
    async (before, says) => {
      h.revoke.mockResolvedValue({ alreadyRevoked: false, before });
      open();
      await typeToConfirm("revoke");
      await userEvent.click(screen.getByRole("button", { name: "Revoke" }));
      await waitFor(() =>
        expect(h.showNotification).toHaveBeenCalledWith(
          expect.objectContaining({
            type: "info",
            title: "Revocation recorded",
            message: expect.stringContaining(says),
          }),
        ),
      );
    },
  );

  it("says it revoked one that was not", async () => {
    h.revoke.mockResolvedValue({
      alreadyRevoked: false,
      before: CapabilityDisposition.ACTIVE,
    });
    open();
    await typeToConfirm("revoke");
    await userEvent.click(screen.getByRole("button", { name: "Revoke" }));
    await waitFor(() =>
      expect(h.showNotification).toHaveBeenCalledWith(
        expect.objectContaining({ type: "success", title: "Revoked" }),
      ),
    );
  });

  // The panel beside the dialog showed the capability as active after the
  // revoke: nothing read its record again.
  it("reads the capability's record again once revoked", async () => {
    h.get.mockResolvedValue({ capability: CAP });
    function Record() {
      const q = useQuery(capabilityDetailQuery(CAP.id));
      return <span>{q.isSuccess ? "read" : "reading"}</span>;
    }
    render(
      <>
        <Record />
        <RevokeCapabilityDialog
          caps={[CAP]}
          onClose={vi.fn()}
          onRevoked={vi.fn()}
        />
      </>,
    );
    await screen.findByText("read");
    expect(h.get).toHaveBeenCalledTimes(1);
    await typeToConfirm("revoke");
    await userEvent.click(screen.getByRole("button", { name: "Revoke" }));
    await waitFor(() => expect(h.get).toHaveBeenCalledTimes(2));
  });
});
