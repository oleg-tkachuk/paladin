import { beforeEach, describe, expect, it, vi } from "vitest";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";

import { render, screen, waitFor, within } from "@/test/utils";

const h = vi.hoisted(() => ({
  getMine: vi.fn(),
  updateMine: vi.fn(),
  applyTheme: vi.fn(),
  user: {
    userId: "0199-user-id",
    subject: "admin",
    displayName: "Ada Admin",
    tenantId: "t-1",
    tenantSlug: "acme",
    roles: ["platform.admin"] as string[],
  },
}));
vi.mock("@/lib/connect/client", () => ({
  userSettingsClient: { getMine: h.getMine, updateMine: h.updateMine },
}));
// As next-themes does, setTheme is a new function for every theme.
vi.mock("next-themes", async () => {
  const { useCallback, useState } = await import("react");
  return {
    useTheme: () => {
      const [theme, setTheme] = useState("dark");
      const apply = useCallback(
        (next: string) => {
          h.applyTheme(next);
          setTheme(next);
        },
        // eslint-disable-next-line react-hooks/exhaustive-deps
        [theme],
      );
      return { theme, setTheme: apply };
    },
  };
});
vi.mock("@/context/AuthContext", () => ({ useAuth: () => ({ user: h.user }) }));
vi.mock("@/context/ScopeContext", () => ({
  useScope: () => ({ tenant: { displayName: "Acme Corp" } }),
}));
vi.mock("@/components/ui/Notification", () => ({
  useNotification: () => ({ showNotification: vi.fn() }),
}));
vi.mock("@/components/layout/PageHeader", () => ({ PageHeader: () => null }));
vi.mock("@/components/features/ChangePasswordCard", () => ({
  ChangePasswordCard: () => null,
}));

import { USER_SETTINGS_QUERY_KEY } from "@/lib/theme";
import ProfilePage from "./page";
import { LOCALE_NOT_APPLIED_NOTE } from "./_constants";

const DEFAULTS = { timezone: "", locale: "", theme: "", resourceVersion: "0" };
const SAVED = {
  timezone: "Europe/London",
  locale: "en-GB",
  theme: "dark",
  resourceVersion: "2",
  updatedAt: { seconds: BigInt(Date.parse("2026-09-30T10:00:00Z") / 1000) },
};

beforeEach(() => {
  h.getMine.mockReset().mockResolvedValue(SAVED);
  h.updateMine.mockReset().mockResolvedValue({});
  h.applyTheme.mockReset();
  h.user.roles = ["platform.admin"];
});

const save = () => screen.getByRole("button", { name: "Save changes" });

describe("ProfilePage account", () => {
  it("names the user, their tenant and what each role is for", async () => {
    h.user.roles = ["platform.admin", "platform.capability-issuer"];
    render(<ProfilePage />);
    expect(screen.getByText("Ada Admin")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Acme Corp" })).toHaveAttribute(
      "href",
      "/tenants/acme",
    );
    // Printed: a tooltip is out of a touch or keyboard user's reach.
    expect(
      screen.getByText(/Issues capabilities for any tenant/),
    ).toBeInTheDocument();
    for (const name of ["Connected applications", "My capabilities"]) {
      expect(screen.getByRole("link", { name })).toBeInTheDocument();
    }
    expect(screen.getByText("0199-user-id")).toBeInTheDocument();
  });

  it("names a tenant.user's tenant without a link it could not open", () => {
    h.user.roles = ["tenant.user"];
    render(<ProfilePage />);
    expect(screen.getByText("Acme Corp")).toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Acme Corp" })).toBeNull();
  });
});

describe("ProfilePage preferences", () => {
  it("says when the settings were never saved", async () => {
    h.getMine.mockResolvedValue(DEFAULTS);
    render(<ProfilePage />);
    expect(
      await screen.findByText("Not saved yet — these are the defaults."),
    ).toBeInTheDocument();
  });

  // The record is written when the console stores a recent item too, so its
  // time was not when the user saved anything.
  it("shows no time of a save nobody made", async () => {
    render(<ProfilePage />);
    await screen.findByLabelText("Timezone");
    expect(screen.queryByText(/2026-09-30/)).toBeNull();
  });

  it("sets the switches apart, as saved when changed", async () => {
    render(<ProfilePage />);
    const heading = await screen.findByRole("heading", {
      name: "Saved as you change them",
    });
    const group = heading.closest("section") as HTMLElement;
    expect(within(group).getAllByRole("switch")).toHaveLength(3);
    expect(group.contains(save())).toBe(false);
  });

  it("says plainly that the console does not apply the locale", async () => {
    render(<ProfilePage />);
    expect(
      await screen.findByText(LOCALE_NOT_APPLIED_NOTE),
    ).toBeInTheDocument();
  });

  it("finds a time zone by searching, each with its time and offset", async () => {
    render(<ProfilePage />);
    await userEvent.click(await screen.findByLabelText("Timezone"));
    await userEvent.type(
      screen.getByRole("combobox", { name: "Search time zones" }),
      "tokyo",
    );
    const option = screen.getByRole("option", { name: /Asia\/Tokyo/ });
    expect(option).toHaveTextContent(/\d\d:\d\d · GMT\+9/);
    await userEvent.click(option);
    expect(screen.getByLabelText("Timezone")).toHaveTextContent("Asia/Tokyo");
    expect(screen.getByText(/^Now there: \d\d:\d\d · GMT/)).toBeInTheDocument();
    expect(save()).toBeEnabled();
    expect(screen.getByText("Unsaved changes.")).toBeInTheDocument();
  });

  it("requires a locale, as the server does", async () => {
    h.getMine.mockResolvedValue({ ...SAVED, locale: "" });
    render(<ProfilePage />);
    expect(await screen.findByText("Required.")).toBeInTheDocument();
    expect(save()).toBeDisabled();
  });

  it("takes a locale that is not listed, once it is one", async () => {
    render(<ProfilePage />);
    await userEvent.click(await screen.findByLabelText("Locale"));
    const search = screen.getByRole("combobox", { name: "Search locales" });
    await userEvent.type(search, "not a tag");
    expect(screen.getByText("Nothing matches.")).toBeInTheDocument();
    await userEvent.clear(search);
    await userEvent.type(search, "de-AT");
    await userEvent.click(
      screen.getByRole("option", { name: /^Use .de-AT.$/ }),
    );
    expect(screen.getByLabelText("Locale")).toHaveTextContent("de-AT");
    expect(screen.getByText(/^Writes /)).toBeInTheDocument();
  });

  // Chosen as "this browser's", not as its name, so it follows the user to a
  // browser in another zone.
  it("goes back to the browser's time zone", async () => {
    const detected = Intl.DateTimeFormat().resolvedOptions().timeZone;
    const offer = () =>
      screen.queryByRole("button", {
        name: `Use this browser's (${detected})`,
      });
    render(<ProfilePage />);
    const field = await screen.findByLabelText("Timezone");
    await userEvent.click(offer()!);
    expect(field).toHaveTextContent(`This browser's (${detected})`);
    expect(offer()).toBeNull();
    await userEvent.click(save());
    await waitFor(() =>
      expect(h.updateMine).toHaveBeenCalledWith(
        expect.objectContaining({ timezone: "" }),
      ),
    );
  });

  // Saving the theme sent the served default, and so chose UTC.
  it("chooses no time zone by saving a theme", async () => {
    h.getMine.mockResolvedValue({ ...SAVED, timezone: "" });
    render(<ProfilePage />);
    await userEvent.click(
      await screen.findByRole("combobox", { name: "Theme" }),
    );
    await userEvent.click(await screen.findByRole("option", { name: "Dusk" }));
    await userEvent.click(save());
    await waitFor(() =>
      expect(h.updateMine).toHaveBeenCalledWith(
        expect.objectContaining({ theme: "dusk", timezone: "" }),
      ),
    );
  });

  it("saves a theme picked from the menu", async () => {
    render(<ProfilePage />);
    const trigger = await screen.findByRole("combobox", { name: "Theme" });
    expect(trigger).toHaveTextContent("Dark");
    await userEvent.click(trigger);
    await userEvent.click(await screen.findByRole("option", { name: "Dusk" }));
    const confirmed = () =>
      screen.getAllByRole("status").some((s) => s.textContent === "Saved");
    expect(confirmed()).toBe(false);
    // Seen before it is saved.
    expect(h.applyTheme).toHaveBeenLastCalledWith("dusk");
    await userEvent.click(save());
    await waitFor(() =>
      expect(h.updateMine).toHaveBeenCalledWith(
        expect.objectContaining({
          theme: "dusk",
          timezone: "Europe/London",
          locale: "en-GB",
        }),
      ),
    );
    // Confirmed beside Save, where it was pressed.
    await waitFor(() => expect(confirmed()).toBe(true));
  });

  it.each([
    [
      "Reset",
      () => userEvent.click(screen.getByRole("button", { name: "Reset" })),
    ],
    ["leaving", async (leave: () => void) => leave()],
  ])("brings the theme back on %s", async (_, undo) => {
    const { unmount } = render(<ProfilePage />);
    await userEvent.click(
      await screen.findByRole("combobox", { name: "Theme" }),
    );
    await userEvent.click(await screen.findByRole("option", { name: "Navy" }));
    expect(h.applyTheme).toHaveBeenLastCalledWith("navy");
    await undo(unmount);
    expect(h.applyTheme).toHaveBeenLastCalledWith("dark");
  });

  it("says the preferences could not be loaded, and offers no Save", async () => {
    h.getMine.mockRejectedValue(new Error("unavailable"));
    render(<ProfilePage />);
    expect(await screen.findByRole("alert")).toHaveTextContent(
      /Preferences could not be loaded/,
    );
    expect(screen.queryByRole("button", { name: /^Save/ })).toBeNull();
  });

  // The shell reads the same settings query on sign-in, so by the time this
  // page mounts the snapshot is usually cached already. The form must show it.
  it("shows settings already in the cache", async () => {
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    });
    client.setQueryData(USER_SETTINGS_QUERY_KEY, {
      ...SAVED,
      timezone: "Asia/Tokyo",
      locale: "uk-UA",
    });
    render(
      <QueryClientProvider client={client}>
        <ProfilePage />
      </QueryClientProvider>,
    );
    expect(await screen.findByLabelText("Timezone")).toHaveTextContent(
      "Asia/Tokyo",
    );
    expect(screen.getByLabelText("Locale")).toHaveTextContent("uk-UA");
  });
});
