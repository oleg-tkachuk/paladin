import { beforeEach, describe, expect, it, vi } from "vitest";
import userEvent from "@testing-library/user-event";
import { render, screen } from "@/test/utils";

vi.mock("next/navigation", () => ({ usePathname: () => "/billing" }));

import PageError from "./error";

const crash = Object.assign(new Error("Cannot read properties of null"), {
  digest: "d-1",
});

describe("PageError", () => {
  beforeEach(() => window.history.replaceState(null, "", "/billing"));

  it("names the page and keeps the exception out of the explanation", () => {
    render(<PageError error={crash} reset={vi.fn()} />);
    expect(
      screen.getByRole("heading", { name: "Billing could not be drawn" }),
    ).toBeInTheDocument();
    expect(
      screen.getByText(/Cannot read properties/).closest("details"),
    ).not.toBeNull();
    expect(
      screen.getByRole("link", { name: "Go to the dashboard" }),
    ).toHaveAttribute("href", "/");
  });

  it("tries again", async () => {
    const reset = vi.fn();
    render(<PageError error={crash} reset={reset} />);
    await userEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(reset).toHaveBeenCalledOnce();
  });

  // Trying again reads the same address, so what it holds can crash again.
  it("offers the page without the filters in its address", () => {
    window.history.replaceState(null, "", "/billing?period=custom");
    render(<PageError error={crash} reset={vi.fn()} />);
    expect(
      screen.getByRole("link", { name: "Open without filters" }),
    ).toHaveAttribute("href", "/billing");
  });

  it("does not offer it when the address holds none", () => {
    render(<PageError error={crash} reset={vi.fn()} />);
    expect(
      screen.queryByRole("link", { name: "Open without filters" }),
    ).not.toBeInTheDocument();
  });
});
