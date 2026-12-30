import { ConnectError, Code } from "@connectrpc/connect";
import { act, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { render } from "@/test/utils";
import {
  DISPLAY_LOCALE,
  formatTime,
  setDisplayTimeZone,
} from "@/lib/format/locale";

const h = vi.hoisted(() => {
  const listeners = new Set<() => void>();
  return {
    getMine: vi.fn(),
    setTheme: vi.fn(),
    theme: "dark",
    subscribe: (l: () => void) => {
      listeners.add(l);
      return () => listeners.delete(l);
    },
    /** Another part of the console applies a theme. */
    change: (next: string) => {
      h.theme = next;
      listeners.forEach((l) => l());
    },
  };
});
vi.mock("@/lib/connect/client", () => ({
  userSettingsClient: { getMine: h.getMine },
}));
// As next-themes does, setTheme is a new function for every theme.
vi.mock("next-themes", async () => {
  const { useSyncExternalStore } = await import("react");
  return {
    useTheme: () => {
      const theme = useSyncExternalStore(h.subscribe, () => h.theme);
      return { theme, setTheme: (next: string) => h.setTheme(next) };
    },
  };
});

import { SettingsSync } from "./SettingsSync";

// 12:00 UTC, which is 21:00 in Tokyo and 12:00 in UTC.
const NOON_UTC = new Date(Date.UTC(2026, 9, 1, 12, 0, 0));
const SAVED = { seconds: 1n };

/** A page that writes a time, as the children of the gate do. */
function Clock() {
  return <p>at {formatTime(NOON_UTC)}</p>;
}

describe("SettingsSync", () => {
  beforeEach(() => {
    h.getMine.mockReset();
    h.setTheme.mockReset();
  });
  afterEach(() => {
    setDisplayTimeZone(undefined);
  });

  it("applies the saved theme", async () => {
    h.getMine.mockResolvedValue({ theme: "light", updatedAt: SAVED });
    render(<SettingsSync>page</SettingsSync>);
    await waitFor(() => expect(h.setTheme).toHaveBeenCalledWith("light"));
  });

  it("leaves a theme previewed since alone", async () => {
    h.getMine.mockResolvedValue({ theme: "light", updatedAt: SAVED });
    render(<SettingsSync>page</SettingsSync>);
    await waitFor(() => expect(h.setTheme).toHaveBeenCalledWith("light"));
    h.setTheme.mockClear();
    act(() => h.change("navy"));
    expect(h.setTheme).not.toHaveBeenCalled();
  });

  // The page's first render is already in the saved zone, not the browser's.
  it("renders the page in the saved time zone", async () => {
    h.getMine.mockResolvedValue({
      theme: "dark",
      timezone: "Asia/Tokyo",
      updatedAt: SAVED,
    });
    render(
      <SettingsSync>
        <Clock />
      </SettingsSync>,
    );
    expect(await screen.findByText("at 21:00:00")).toBeInTheDocument();
  });

  // A recent item or a theme saves the row too; that chooses no zone.
  it("keeps the browser's zone while none is chosen, whatever was saved", async () => {
    setDisplayTimeZone("Asia/Tokyo");
    h.getMine.mockResolvedValue({
      theme: "system",
      timezone: "",
      updatedAt: SAVED,
    });
    render(
      <SettingsSync>
        <Clock />
      </SettingsSync>,
    );
    const browser = new Intl.DateTimeFormat(DISPLAY_LOCALE, {
      timeStyle: "medium",
    }).format(NOON_UTC);
    expect(await screen.findByText(`at ${browser}`)).toBeInTheDocument();
  });

  it("renders nothing until the read settles", () => {
    h.getMine.mockReturnValue(new Promise(() => {}));
    render(<SettingsSync>page</SettingsSync>);
    expect(screen.queryByText("page")).toBeNull();
  });

  it.each([
    [
      "an unknown theme",
      () => h.getMine.mockResolvedValue({ theme: "midnight" }),
    ],
    [
      "no saved settings",
      () => h.getMine.mockRejectedValue(new ConnectError("", Code.NotFound)),
    ],
    [
      "a failed read",
      () => h.getMine.mockRejectedValue(new ConnectError("", Code.Unavailable)),
    ],
  ])(
    "keeps the current theme on %s and still renders the page",
    async (_, arrange) => {
      arrange();
      render(<SettingsSync>page</SettingsSync>);
      expect(await screen.findByText("page")).toBeInTheDocument();
      expect(h.setTheme).not.toHaveBeenCalled();
    },
  );
});
