import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor, typeToConfirm } from "@/test/utils";
import userEvent from "@testing-library/user-event";

const h = vi.hoisted(() => ({
  revoke: vi.fn(),
  showNotification: vi.fn(),
}));
vi.mock("@/lib/connect/client", () => ({
  apiTokenClient: { revokeAPIToken: h.revoke },
}));
vi.mock("@/components/ui/Notification", () => ({
  useNotification: () => ({ showNotification: h.showNotification }),
}));

import type { APIToken } from "@/gen/paladin/admin/v1/api_token_service_pb";
import { RevokeTokenDialog } from "./RevokeTokenDialog";

const TOKEN = {
  name: "tenants/acme/apiTokens/t1",
  prefix: "ab12",
  displayName: "ci",
  scopes: ["bucket:photos"],
} as APIToken;

const OTHER = {
  name: "tenants/acme/apiTokens/t2",
  prefix: "cd34",
  displayName: "nightly",
  scopes: [] as string[],
} as APIToken;

function open(tokens: readonly APIToken[] = [TOKEN]) {
  const onClose = vi.fn();
  const onRevoked = vi.fn();
  render(
    <RevokeTokenDialog
      tokens={tokens}
      onClose={onClose}
      onRevoked={onRevoked}
    />,
  );
  return { onClose, onRevoked };
}

describe("RevokeTokenDialog", () => {
  beforeEach(() => {
    h.revoke.mockReset();
    h.revoke.mockResolvedValue({});
    h.showNotification.mockReset();
  });

  it("names the token and warns the revoke is final", () => {
    open();
    const dialog = screen.getByRole("alertdialog", { name: "Revoke ci?" });
    expect(dialog).toHaveTextContent("paladin_pat_ab12…");
    // What tells an operator what will stop.
    expect(dialog).toHaveTextContent("Last usednever");
    expect(dialog).toHaveTextContent("Reachesbucket:photos");
    expect(screen.getByRole("note")).toHaveTextContent(/cannot be undone/);
  });

  it("revokes only once confirmed", async () => {
    const { onRevoked } = open();
    expect(h.revoke).not.toHaveBeenCalled();
    await typeToConfirm("revoke");
    await userEvent.click(screen.getByRole("button", { name: "Revoke" }));
    await waitFor(() =>
      expect(h.revoke).toHaveBeenCalledWith({ name: TOKEN.name }),
    );
    expect(onRevoked).toHaveBeenCalledOnce();
  });

  it("stays open on a refusal, with why", async () => {
    h.revoke.mockRejectedValue(new Error("permission denied"));
    const { onClose, onRevoked } = open();
    await typeToConfirm("revoke");
    await userEvent.click(screen.getByRole("button", { name: "Revoke" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "permission denied",
    );
    expect(onClose).not.toHaveBeenCalled();
    expect(onRevoked).not.toHaveBeenCalled();
  });

  it("revokes a selection, and says how far it got before a refusal", async () => {
    h.revoke
      .mockResolvedValueOnce({})
      .mockRejectedValueOnce(new Error("permission denied"));
    const { onClose, onRevoked } = open([TOKEN, OTHER]);
    expect(
      screen.getByRole("alertdialog", { name: "Revoke 2 tokens?" }),
    ).toHaveTextContent(
      "nightly (paladin_pat_cd34…): Whole tenant, never used",
    );
    await typeToConfirm("revoke");
    await userEvent.click(screen.getByRole("button", { name: "Revoke" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "1 of 2 revoked, then: permission denied",
    );
    expect(onClose).not.toHaveBeenCalled();
    expect(onRevoked).toHaveBeenCalledOnce();
  });

  it("revokes nothing on cancel", async () => {
    const { onClose } = open();
    await userEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(onClose).toHaveBeenCalled();
    expect(h.revoke).not.toHaveBeenCalled();
  });
});
