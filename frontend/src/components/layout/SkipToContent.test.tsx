import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

import { MAIN_ID, SKIP_LABEL, SkipToContent } from "./SkipToContent";

describe("SkipToContent", () => {
  it("is the first stop of Tab, and moves the focus past the navigation", async () => {
    render(
      <>
        <SkipToContent />
        <a href="/buckets">Buckets</a>
        <main id={MAIN_ID} tabIndex={-1} />
      </>,
    );
    await userEvent.tab();
    expect(screen.getByRole("link", { name: SKIP_LABEL })).toHaveFocus();
    await userEvent.keyboard("{Enter}");
    expect(screen.getByRole("main")).toHaveFocus();
    // The hash is left alone: lists keep their state in the URL.
    expect(window.location.hash).toBe("");
  });
});
