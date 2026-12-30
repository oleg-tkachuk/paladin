import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@/test/utils";
import userEvent from "@testing-library/user-event";

const h = vi.hoisted(() => ({ createUser: vi.fn() }));
vi.mock("@/hooks/useUserAdmin", () => ({
  useUserAdmin: () => ({ busy: false, createUser: h.createUser }),
}));

import { GENERATED_PASSWORD_LENGTH } from "@/lib/password";
import { OWN_TENANT_LABEL, UserCreateDialog } from "./UserCreateDialog";

const TENANTS = [{ tenantId: "t-2", slug: "acme", displayName: "Acme" }];

function show() {
  render(
    <UserCreateDialog
      isOpen
      onClose={vi.fn()}
      onCreated={vi.fn()}
      tenants={TENANTS}
    />,
  );
}

// Picked by hand: the dialog assumes no tenant.
async function pickTenant(name: string) {
  await userEvent.click(screen.getByLabelText(/^Tenant/));
  await userEvent.click(screen.getByRole("option", { name }));
}

async function fill(tenant = OWN_TENANT_LABEL) {
  await pickTenant(tenant);
  fireEvent.change(screen.getByLabelText(/Subject/), {
    target: { value: "alice" },
  });
  fireEvent.change(screen.getByLabelText(/Initial password/), {
    target: { value: "a-long-enough-password" },
  });
}

const submitForm = () =>
  fireEvent.submit(
    screen.getByRole("button", { name: "Create user" }).closest("form")!,
  );

describe("UserCreateDialog", () => {
  beforeEach(() => {
    h.createUser.mockReset();
    h.createUser.mockResolvedValue({ ok: true });
  });

  // The empty option sends no parent, which CreateUser reads as the caller's
  // tenant; labelling it "no tenant" promised something the API never does.
  it("offers the caller's own tenant, and sends no parent for it", async () => {
    show();
    expect(screen.queryByText(/no tenant/i)).toBeNull();

    await fill();
    submitForm();

    await waitFor(() => expect(h.createUser).toHaveBeenCalledTimes(1));
    expect(h.createUser.mock.calls[0][0].parent).toBe("");
  });

  it("sends the picked tenant as the parent", async () => {
    show();
    await fill("Acme");
    submitForm();

    await waitFor(() => expect(h.createUser).toHaveBeenCalledTimes(1));
    expect(h.createUser.mock.calls[0][0].parent).toBe("tenants/t-2");
  });

  // A user cannot be moved afterwards, so no tenant is taken for granted.
  it("holds the create until a tenant is picked", async () => {
    show();
    fireEvent.change(screen.getByLabelText(/Subject/), {
      target: { value: "alice" },
    });
    expect(screen.getByText("Pick the user's tenant.")).toBeInTheDocument();
    submitForm();
    expect(h.createUser).not.toHaveBeenCalled();
    await pickTenant("Acme");
    expect(screen.queryByText("Pick the user's tenant.")).toBeNull();
  });

  it("generates a password, shown so it can be passed on", async () => {
    show();
    await fill();
    const field = () => screen.getByLabelText(/Initial password/);
    expect(field()).toHaveAttribute("type", "password");
    await userEvent.click(screen.getByRole("button", { name: "Generate" }));
    expect(field()).toHaveAttribute("type", "text");
    const made = (field() as HTMLInputElement).value;
    expect(made).toHaveLength(GENERATED_PASSWORD_LENGTH);
    submitForm();
    await waitFor(() => expect(h.createUser).toHaveBeenCalledTimes(1));
    expect(h.createUser.mock.calls[0][0].initialPassword).toBe(made);
  });

  it("says what the held submit is waiting for", async () => {
    show();
    expect(
      screen.getByText("Enter a subject to continue."),
    ).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText(/Subject/), {
      target: { value: "alice" },
    });
    await pickTenant("Acme");
    expect(
      screen.getByText("The password needs at least 12 characters."),
    ).toBeInTheDocument();
  });

  it("sends the roles that are ticked", async () => {
    show();
    await fill();
    fireEvent.click(screen.getByLabelText(/^tenant\.admin/));
    submitForm();
    await waitFor(() => expect(h.createUser).toHaveBeenCalledTimes(1));
    expect(h.createUser.mock.calls[0][0].roles).toEqual([
      "tenant.user",
      "tenant.admin",
    ]);
  });

  it("says a role that grants nothing does so", () => {
    show();
    expect(screen.getByText(/Grants nothing yet/)).toBeInTheDocument();
  });

  // On a failed tenant read the select offered only the operator's own
  // tenant, which read as there being no other tenant to put a user in.
  // Creating in the own tenant still works, so it is disclosed, not blocked.
  it("discloses a failed tenant list without holding the own-tenant create", async () => {
    const retry = vi.fn();
    render(
      <UserCreateDialog
        isOpen
        onClose={vi.fn()}
        onCreated={vi.fn()}
        tenants={[]}
        tenantsFailed={{ reason: "unavailable: upstream", retry }}
      />,
    );
    expect(screen.getByRole("alert")).toHaveTextContent(
      /Tenants could not be loaded/,
    );
    await userEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(retry).toHaveBeenCalledOnce();

    await fill();
    submitForm();
    await waitFor(() => expect(h.createUser).toHaveBeenCalledTimes(1));
  });
});
