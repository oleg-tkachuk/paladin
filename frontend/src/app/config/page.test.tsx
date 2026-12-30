import { beforeEach, describe, expect, it, vi } from "vitest";
import userEvent from "@testing-library/user-event";

import { render, screen, waitFor, within } from "@/test/utils";

const h = vi.hoisted(() => ({
  config: {
    config: "" as string | null,
    defaults: null as string | null,
    path: "/app/configs/config.yaml" as string | null,
    loading: false,
    error: null as Error | null,
    refresh: vi.fn(),
  },
  copy: vi.fn(),
  save: vi.fn(),
}));
vi.mock("@/lib/saveText", () => ({ saveText: h.save }));

vi.mock("@/hooks/useConfig", () => ({ useConfig: () => h.config }));
vi.mock("@/components/layout/PageHeader", () => ({
  PageHeader: ({ actions }: { actions?: React.ReactNode }) => (
    <div>{actions}</div>
  ),
}));
vi.mock("@/lib/utils", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/utils")>()),
  copyToClipboard: h.copy,
}));

import { COPIED_NOTICE } from "@/components/ui/IdentifierCopy";
import { EXPORT_CSV_LABEL } from "@/components/ui/ExportCsvButton";
import { CSV_BYTE_ORDER_MARK } from "@/lib/table/csv";
import { REDACTED_LABEL } from "@/lib/configView";

import ConfigPage from "./page";

const YAML = `app:
  name: paladin-core
logger:
  level: info
  development: false
datastores:
  postgres:
    dsn: postgres://paladin_app@pg/paladin
    password: '***'
`;

beforeEach(() => {
  h.config.config = YAML;
  h.config.defaults = null;
  h.config.error = null;
  h.config.loading = false;
  h.copy.mockReset().mockResolvedValue(true);
  h.save.mockReset();
});

const section = (key: string) =>
  screen.getByRole("region", { name: new RegExp(`^${key}`) });

describe("ConfigPage", () => {
  it("lists each section with its settings", () => {
    render(<ConfigPage />);
    expect(
      screen
        .getAllByRole("region")
        .map((r) => r.getAttribute("aria-labelledby")),
    ).toEqual([
      "config-app-title",
      "config-logger-title",
      "config-datastores-title",
    ]);
    expect(within(section("logger")).getByText("level")).toBeInTheDocument();
    expect(within(section("logger")).getByText("info")).toBeInTheDocument();
  });

  it("narrows to one section", async () => {
    render(<ConfigPage />);
    await userEvent.click(screen.getByRole("combobox", { name: "Section" }));
    await userEvent.click(
      await screen.findByRole("option", { name: "logger (2)" }),
    );
    expect(screen.getAllByRole("region")).toHaveLength(1);
    expect(section("logger")).toBeInTheDocument();
  });

  const WITH_UNSET = YAML + "auth:\n  signing_key_secret: null\n";

  it("leaves unset settings out until asked", async () => {
    h.config.config = WITH_UNSET;
    render(<ConfigPage />);
    expect(screen.queryByRole("region", { name: /^auth/ })).toBeNull();
    await userEvent.click(screen.getByRole("switch", { name: "Show unset" }));
    expect(screen.getByRole("region", { name: /^auth/ })).toBeInTheDocument();
  });

  // Not "empty": the section is there, and holds settings.
  it("says a section holds only unset settings, and shows them", async () => {
    h.config.config = WITH_UNSET;
    window.history.replaceState(null, "", "/config?section=auth");
    render(<ConfigPage />);
    expect(screen.queryByText("The configuration is empty.")).toBeNull();
    await userEvent.click(screen.getByRole("button", { name: "Show unset" }));
    expect(
      within(section("auth")).getByText("signing_key_secret"),
    ).toBeInTheDocument();
  });

  it("opens the view a link names, and writes its own", async () => {
    window.history.replaceState(null, "", "/config?q=level&section=logger");
    render(<ConfigPage />);
    expect(screen.getAllByRole("region")).toHaveLength(1);
    expect(within(section("logger")).getByText("level")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "YAML" }));
    await waitFor(() =>
      expect(window.location.search).toBe("?q=level&section=logger&view=yaml"),
    );
  });

  it("gives each setting an address, and marks the one it opens on", () => {
    window.history.replaceState(null, "", "/config#logger.level");
    render(<ConfigPage />);
    expect(screen.getByRole("link", { name: "level" })).toHaveAttribute(
      "href",
      "#logger.level",
    );
    expect(document.getElementById("logger.level")).toHaveClass(
      "bg-primary/10",
    );
  });

  it("marks what differs from the defaults, and shows only that", async () => {
    h.config.defaults = YAML.replace("info", "warn");
    render(<ConfigPage />);
    expect(document.getElementById("logger.level")).toHaveTextContent(
      "changeddefault: warn",
    );
    expect(document.getElementById("app.name")).not.toHaveTextContent(
      "changed",
    );
    await userEvent.click(screen.getByRole("switch", { name: "Changed only" }));
    expect(screen.getAllByRole("region")).toHaveLength(1);
    expect(document.getElementById("app.name")).toBeNull();
  });

  it("marks a search in the YAML and steps through its matches", async () => {
    window.history.replaceState(null, "", "/config?q=paladin&view=yaml");
    render(<ConfigPage />);
    const current = () => document.querySelector("mark[aria-current]");
    const marks = document.querySelectorAll("mark");
    expect(marks).toHaveLength(3);
    expect(screen.getByText("Match 1 of 3")).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Next match" }));
    expect(current()).toBe(marks[1]);
    await userEvent.click(
      screen.getByRole("button", { name: "Previous match" }),
    );
    await userEvent.click(
      screen.getByRole("button", { name: "Previous match" }),
    );
    expect(current()).toBe(marks[2]);
  });

  it("narrows Compare to the settings a search matches", () => {
    h.config.defaults = YAML.replace("info", "warn").replace("-core", "");
    window.history.replaceState(null, "", "/config?q=level&view=compare");
    render(<ConfigPage />);
    const table = screen.getByRole("table");
    expect(table).toHaveTextContent("logger.level");
    expect(table).not.toHaveTextContent("app.name");
    expect(screen.getByText("1 of 2 settings that differ")).toBeInTheDocument();
  });

  it("links the configuration reference", () => {
    render(<ConfigPage />);
    expect(
      screen.getByRole("link", { name: "Configuration reference" }),
    ).toHaveAttribute("href", expect.stringMatching(/configuration\.md$/));
  });

  it("says a secret was redacted, and counts it", () => {
    render(<ConfigPage />);
    expect(
      within(section("datastores")).getByText(/secret · redacted/),
    ).toBeInTheDocument();
    expect(screen.getByText(/1 secret redacted/)).toBeInTheDocument();
    expect(screen.getByText(/3 sections, 5 settings/)).toBeInTheDocument();
  });

  it("narrows to what a search matches", async () => {
    render(<ConfigPage />);
    await userEvent.type(
      screen.getByRole("searchbox", { name: "Search the configuration" }),
      "paladin_app",
    );
    expect(screen.queryByRole("region", { name: /^logger/ })).toBeNull();
    expect(
      within(section("datastores")).getByText("postgres.dsn"),
    ).toBeInTheDocument();
    expect(
      within(section("datastores")).queryByText("postgres.password"),
    ).toBeNull();
  });

  it("exports the settings shown, each under its full path", async () => {
    render(<ConfigPage />);
    await userEvent.type(
      screen.getByRole("searchbox", { name: "Search the configuration" }),
      "postgres",
    );
    await userEvent.click(
      screen.getByRole("button", { name: EXPORT_CSV_LABEL }),
    );
    await waitFor(() => expect(h.save).toHaveBeenCalledTimes(1));
    const [text, fileName] = h.save.mock.calls[0] as [string, string];
    expect(fileName).toMatch(/^config-\d{8}-\d{6}\.csv$/);
    expect(text.replace(CSV_BYTE_ORDER_MARK, "").split("\r\n")).toEqual([
      '"Section","Setting","Value"',
      '"datastores","datastores.postgres.dsn","postgres://paladin_app@pg/paladin"',
      `"datastores","datastores.postgres.password","${REDACTED_LABEL}"`,
      "",
    ]);
  });

  it("offers no export outside the sections", async () => {
    render(<ConfigPage />);
    await userEvent.click(screen.getByRole("button", { name: "YAML" }));
    expect(screen.queryByRole("button", { name: EXPORT_CSV_LABEL })).toBeNull();
  });

  it("copies one section as YAML", async () => {
    render(<ConfigPage />);
    await userEvent.click(
      screen.getByRole("button", { name: "Copy section app" }),
    );
    expect(h.copy).toHaveBeenCalledWith("app:\n  name: paladin-core\n");
    // Confirmed on the button itself.
    expect(await screen.findByText(COPIED_NOTICE)).toBeInTheDocument();
  });

  it("shows the YAML as it came, one toggle away", async () => {
    render(<ConfigPage />);
    await userEvent.click(screen.getByRole("button", { name: "YAML" }));
    expect(screen.getByText(/name: paladin-core/)).toBeInTheDocument();
    expect(screen.queryAllByRole("region")).toHaveLength(0);
  });

  it("diffs the running configuration against one pasted in", async () => {
    render(<ConfigPage />);
    await userEvent.click(screen.getByRole("button", { name: "Compare" }));
    const box = screen.getByLabelText("Compare with");
    await userEvent.click(box);
    // Checked in with a comment, the secret in clear and another level.
    await userEvent.paste(
      "# checked in\n" +
        YAML.replace("'***'", "s3cret").replace("info", "debug"),
    );
    expect(
      screen.getByRole("row", { name: "logger.level debug info" }),
    ).toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "YAML diff" }));
    const diff = screen.getByRole("table", {
      name: "Changes from pasted to running",
    });
    expect(diff).toHaveTextContent("level: debug");
    expect(diff).toHaveTextContent("level: info");
    expect(diff).not.toHaveTextContent("s3cret");
    expect(screen.getByText("1 added, 1 removed")).toBeInTheDocument();
  });

  // The defaults come from the server, so Compare opens on what this
  // deployment changed, and a pasted copy is one click away.
  it("diffs the running configuration against the defaults", async () => {
    h.config.defaults = YAML.replace("paladin-core", "''").replace(
      "dsn: postgres://paladin_app@pg/paladin",
      "dsn: ''",
    );
    render(<ConfigPage />);
    await userEvent.click(screen.getByRole("button", { name: "Compare" }));
    expect(
      screen.getByRole("button", { name: "Defaults", pressed: true }),
    ).toBeInTheDocument();
    const diff = screen.getByRole("table", {
      name: "Settings that differ, Defaults and Running",
    });
    expect(diff).toHaveTextContent("app.namenot setpaladin-core");
    expect(diff).not.toHaveTextContent("logger.level");
    await userEvent.click(
      screen.getByRole("button", { name: "A pasted config.yaml" }),
    );
    expect(screen.getByLabelText("Compare with")).toBeInTheDocument();
  });

  it("offers no defaults a server did not send", async () => {
    render(<ConfigPage />);
    await userEvent.click(screen.getByRole("button", { name: "Compare" }));
    expect(screen.getByRole("button", { name: "Defaults" })).toBeDisabled();
  });

  it("says when the pasted text is not YAML", async () => {
    render(<ConfigPage />);
    await userEvent.click(screen.getByRole("button", { name: "Compare" }));
    await userEvent.click(screen.getByLabelText("Compare with"));
    await userEvent.paste("app: [unclosed");
    expect(
      screen.getByText("The pasted text is not YAML."),
    ).toBeInTheDocument();
  });

  it("shows a document that is not YAML as text, and says so", () => {
    h.config.config = "app: [unclosed";
    render(<ConfigPage />);
    expect(screen.getByText(/not YAML/)).toBeInTheDocument();
    expect(screen.getByText("app: [unclosed")).toBeInTheDocument();
  });

  it("says why it could not read the configuration", async () => {
    h.config.config = null;
    h.config.error = new Error("permission denied");
    render(<ConfigPage />);
    expect(screen.getByRole("alert")).toHaveTextContent("permission denied");
    expect(screen.getByText(/platform.admin/)).toBeInTheDocument();
    h.config.refresh.mockClear();
    await userEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(h.config.refresh).toHaveBeenCalledTimes(1);
  });
});
