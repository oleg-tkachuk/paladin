import { beforeEach, describe, expect, it, vi } from "vitest";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";

import { formatDate } from "@/lib/format/locale";
import { DEFAULT_PAGE_SIZE } from "@/lib/table/paging";
import {
  fireEvent,
  render,
  screen,
  typeToConfirm,
  waitFor,
} from "@/test/utils";

const FORMER = "01a1e6cd-2efe-7a61-a78e-5ecad091c778";

const h = vi.hoisted(() => ({
  slugs: [] as unknown[],
  enforced: true,
  error: null as string | null,
  refetch: vi.fn(),
  releaseSlug: vi.fn(),
  notify: vi.fn(),
}));

vi.mock("@/hooks/useRetiredTenantSlugs", () => ({
  useRetiredTenantSlugs: () => ({
    slugs: h.slugs,
    enforced: h.enforced,
    loading: false,
    error: h.error,
    refetch: h.refetch,
    releaseSlug: h.releaseSlug,
  }),
}));
vi.mock("@/components/ui/Notification", () => ({
  useNotification: () => ({ showNotification: h.notify }),
}));

import { RetiredSlugs } from "./RetiredSlugs";

function retired(slug: string, releaseTime?: Date) {
  return {
    name: `retiredTenantSlugs/${slug}`,
    slug,
    formerTenantId: FORMER,
    retireTime: timestampFromDate(new Date()),
    releaseTime: releaseTime ? timestampFromDate(releaseTime) : undefined,
  };
}

describe("RetiredSlugs", () => {
  beforeEach(() => {
    h.slugs = [];
    h.enforced = true;
    h.error = null;
    h.refetch.mockReset();
    h.releaseSlug.mockReset().mockResolvedValue(undefined);
    h.notify.mockReset();
  });

  it("says when there are none", () => {
    render(<RetiredSlugs />);
    expect(screen.getByText(/No retired slugs/)).toBeInTheDocument();
  });

  it("lists each slug with the tenant that held it", () => {
    h.slugs = [retired("acme")];
    render(<RetiredSlugs />);
    expect(screen.getByText("acme")).toBeInTheDocument();
    expect(screen.getByText(FORMER)).toBeInTheDocument();
  });

  it("says when each slug is released, or that it is kept", () => {
    const release = new Date("2027-02-15T12:00:00Z");
    h.slugs = [retired("timed", release), retired("kept")];
    render(<RetiredSlugs />);
    expect(
      screen.getByRole("columnheader", { name: "Releases" }),
    ).toBeInTheDocument();
    expect(screen.getByText(formatDate(release))).toBeInTheDocument();
    expect(screen.getByText("Until released")).toBeInTheDocument();
  });

  it("says when reservation is off", () => {
    h.enforced = false;
    render(<RetiredSlugs />);
    expect(screen.getByText(/Reservation is off/)).toBeInTheDocument();
  });

  it("releases only after the slug is typed", async () => {
    h.slugs = [retired("acme")];
    render(<RetiredSlugs />);
    screen.getByRole("button", { name: "Release acme" }).click();
    const confirm = await screen.findByRole("button", { name: "Release slug" });
    expect(confirm).toBeDisabled();
    expect(h.releaseSlug).not.toHaveBeenCalled();
    await typeToConfirm("acme");
    confirm.click();
    await waitFor(() => expect(h.releaseSlug).toHaveBeenCalledWith("acme"));
    await waitFor(() =>
      expect(h.notify).toHaveBeenCalledWith(
        expect.objectContaining({ type: "success" }),
      ),
    );
  });

  it("keeps a refused release in the dialog", async () => {
    h.slugs = [retired("acme")];
    h.releaseSlug.mockRejectedValue(new Error("denied"));
    render(<RetiredSlugs />);
    screen.getByRole("button", { name: "Release acme" }).click();
    const confirm = await screen.findByRole("button", { name: "Release slug" });
    await typeToConfirm("acme");
    confirm.click();
    expect(await screen.findByRole("alert")).toHaveTextContent("denied");
    expect(screen.getByRole("textbox")).toHaveValue("acme");
    expect(h.notify).not.toHaveBeenCalled();
  });

  it("names each copy button by its slug", () => {
    h.slugs = [retired("acme")];
    render(<RetiredSlugs />);
    expect(
      screen.getByRole("button", { name: "Copy slug acme" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: "Copy former tenant ID of acme" }),
    ).toBeInTheDocument();
  });

  it("pages a long list and finds a slug past the first page", () => {
    const page = Number(DEFAULT_PAGE_SIZE);
    const many = page + 5;
    h.slugs = Array.from({ length: many }, (_, i) => retired(`slug-${i}`));
    render(<RetiredSlugs />);
    expect(screen.getAllByRole("button", { name: /^Release / })).toHaveLength(
      page,
    );
    const last = `slug-${many - 1}`;
    expect(screen.queryByText(last)).toBeNull();
    fireEvent.change(
      screen.getByRole("searchbox", { name: "Search retired slugs" }),
      { target: { value: last } },
    );
    expect(screen.getByText(last)).toBeInTheDocument();
    expect(screen.getByText(`1 of ${many}`)).toBeInTheDocument();
  });

  it("offers a retry when the slugs cannot be read", () => {
    h.error = "unavailable";
    render(<RetiredSlugs />);
    expect(screen.getByRole("alert")).toHaveTextContent(
      /Retired slugs could not be loaded/,
    );
    fireEvent.click(screen.getByRole("button", { name: /retry|try again/i }));
    expect(h.refetch).toHaveBeenCalledOnce();
  });
});
