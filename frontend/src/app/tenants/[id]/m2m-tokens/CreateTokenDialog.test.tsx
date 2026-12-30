import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "@/test/utils";

const h = vi.hoisted(() => ({
  create: vi.fn(),
  collections: vi.fn(),
  showNotification: vi.fn(),
}));
vi.mock("@/lib/connect/client", () => ({
  apiTokenClient: { createAPIToken: h.create },
  collectionClient: { listCollections: h.collections },
}));
vi.mock("@/components/ui/Notification", () => ({
  useNotification: () => ({ showNotification: h.showNotification }),
}));

import type { APIToken } from "@/gen/paladin/admin/v1/api_token_service_pb";
import { SAVE_FIRST } from "@/components/features/SavedSecretCheck";
import { AUDIENCE_CHOICES } from "./_constants";
import { CreateTokenDialog } from "./CreateTokenDialog";

const choose = (reach: string) =>
  fireEvent.click(screen.getByRole("radio", { name: reach }));
const WHOLE = "Whole tenant";
const SOME = "Only these buckets";

function open(replacing: APIToken | null = null) {
  render(
    <CreateTokenDialog
      open
      tenantId="t-1"
      replacing={replacing}
      onClose={vi.fn()}
      onCreated={vi.fn()}
    />,
  );
}

describe("CreateTokenDialog", () => {
  beforeEach(() => {
    h.create.mockReset();
    h.showNotification.mockReset();
    h.collections.mockReset().mockResolvedValue({
      collections: [
        {
          collection: "invoices",
          bucket: "storageBackends/main/buckets/photos",
        },
      ],
      page: { nextPageToken: "" },
    });
  });

  it("does not offer the admin plane, which a roleless token cannot reach", () => {
    open();
    const planes = screen.getByRole("group", { name: "Planes" });
    const offered = within(planes).getAllByRole("checkbox");
    expect(offered).toHaveLength(AUDIENCE_CHOICES.length);
    expect(
      within(planes).queryByRole("checkbox", { name: "admin" }),
    ).toBeNull();
    expect(planes).toHaveTextContent(/carries no roles/);
  });

  it("says what the held submit is waiting for", () => {
    open();
    expect(screen.getByText("Enter a name to continue.")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText(/Name/), {
      target: { value: "ci" },
    });
    expect(
      screen.getByText("Choose what data it reaches."),
    ).toBeInTheDocument();
    choose(SOME);
    expect(
      screen.getByText("Add a bucket, or choose the whole tenant."),
    ).toBeInTheDocument();
    const scopes = screen.getByLabelText("Scopes");
    fireEvent.change(scopes, { target: { value: "nonsense" } });
    fireEvent.blur(scopes);
    expect(screen.getByText("Fix the scopes to continue.")).toBeInTheDocument();
    expect(screen.getByText("Not a scope: nonsense.")).toBeInTheDocument();
  });

  it("keeps a failed create in the dialog, with the reason", async () => {
    h.create.mockRejectedValue(new Error("boom"));
    open();
    fireEvent.change(screen.getByLabelText(/Name/), {
      target: { value: "ci" },
    });
    choose(WHOLE);
    fireEvent.submit(
      screen.getByRole("button", { name: "Create token" }).closest("form")!,
    );
    expect(await screen.findByRole("alert")).toHaveTextContent("boom");
  });

  it("writes the scope of a picked collection", async () => {
    h.create.mockReturnValue(new Promise(() => {}));
    open();
    fireEvent.change(screen.getByLabelText(/Name/), {
      target: { value: "ci" },
    });
    choose(SOME);
    const picker = screen.getByLabelText("Add a bucket or collection");
    await waitFor(() => expect(picker).toHaveTextContent("Choose one"));
    fireEvent.click(picker);
    fireEvent.click(
      await screen.findByRole("option", {
        name: "Collection invoices in photos",
      }),
    );
    fireEvent.click(screen.getByRole("button", { name: "Create token" }));
    expect(h.create.mock.calls[0][0].scopes).toEqual([
      "collection:photos/invoices",
    ]);
  });

  it("copies the settings of a token it replaces, and says what it cannot", () => {
    h.create.mockReturnValue(new Promise(() => {}));
    open({
      id: "t1",
      displayName: "ci-uploader",
      scopes: ["bucket:photos"],
      audience: ["data", "admin"],
      roles: ["uploader"],
      rateLimit: { case: "rateLimitRpm", value: 60 },
    } as unknown as APIToken);
    expect(screen.getByRole("note")).toHaveTextContent("uploader");
    fireEvent.click(screen.getByRole("button", { name: "Create token" }));
    expect(h.create.mock.calls[0][0]).toMatchObject({
      displayName: "ci-uploader",
      scopes: ["bucket:photos"],
      audience: ["data"],
      rateLimit: { case: "rateLimitRpm", value: 60 },
    });
  });

  it("says why it stays open while the secret is unconfirmed", async () => {
    h.create.mockResolvedValue({ token: "paladin_pat_fake", apiToken: null });
    open();
    fireEvent.change(screen.getByLabelText(/Name/), {
      target: { value: "ci" },
    });
    choose(WHOLE);
    fireEvent.click(screen.getByRole("button", { name: "Create token" }));
    await screen.findByDisplayValue("paladin_pat_fake");
    expect(screen.queryByText(SAVE_FIRST)).toBeNull();
    fireEvent.keyDown(screen.getByRole("dialog"), { key: "Escape" });
    expect(screen.getByText(SAVE_FIRST)).toBeInTheDocument();
    expect(screen.getByRole("checkbox")).toHaveFocus();
  });

  // "No cap" is its own value, never a 0 the server reads as "admits no
  // request"; a typed 0 is that cap.
  describe("rate limit", () => {
    const toggle = () =>
      screen
        .getByLabelText(/Rate limit/)
        .parentElement!.querySelector("button[aria-pressed]") as HTMLElement;
    const submit = () =>
      fireEvent.submit(
        screen.getByRole("button", { name: "Create token" }).closest("form")!,
      );
    const named = () => {
      fireEvent.change(screen.getByLabelText(/Name/), {
        target: { value: "ci" },
      });
      choose(WHOLE);
    };

    it("creates an uncapped token by default", () => {
      h.create.mockReturnValue(new Promise(() => {}));
      open();
      named();
      submit();
      expect(h.create.mock.calls[0][0].rateLimit).toEqual({
        case: "unlimitedRate",
        value: true,
      });
    });

    it("sends a typed 0 as a cap", () => {
      h.create.mockReturnValue(new Promise(() => {}));
      open();
      named();
      fireEvent.click(toggle());
      fireEvent.change(screen.getByLabelText(/Rate limit/), {
        target: { value: "0" },
      });
      submit();
      expect(h.create.mock.calls[0][0].rateLimit).toEqual({
        case: "rateLimitRpm",
        value: 0,
      });
    });

    it("holds the submit while the cap is on but empty", () => {
      open();
      named();
      fireEvent.click(toggle());
      expect(
        screen.getByText("Set the rate limit, or make it Unlimited."),
      ).toBeInTheDocument();
      submit();
      expect(h.create).not.toHaveBeenCalled();
    });
  });
});
