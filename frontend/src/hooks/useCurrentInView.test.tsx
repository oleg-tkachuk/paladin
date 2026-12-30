import { render } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { useCurrentInView } from "./useCurrentInView";

const ROW_WIDTH = 300;
const ENTRY_WIDTH = 100;
const ENTRY_LEFT = 500;

function Row({ current }: { current: string }) {
  const row = useCurrentInView<HTMLUListElement>(current);
  return (
    <ul ref={row} data-testid="row">
      {["a", "b"].map((name) => (
        <li key={name}>
          <button aria-current={name === current ? "page" : undefined}>
            {name}
          </button>
        </li>
      ))}
    </ul>
  );
}

describe("useCurrentInView", () => {
  afterEach(() => vi.restoreAllMocks());

  it("centres the current entry by moving the row, never the page", () => {
    vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockReturnValue(
      ROW_WIDTH,
    );
    vi.spyOn(HTMLElement.prototype, "offsetWidth", "get").mockReturnValue(
      ENTRY_WIDTH,
    );
    vi.spyOn(HTMLElement.prototype, "offsetLeft", "get").mockReturnValue(
      ENTRY_LEFT,
    );
    const page = vi.spyOn(Element.prototype, "scrollIntoView");

    const { getByTestId } = render(<Row current="b" />);

    expect(getByTestId("row").scrollLeft).toBe(
      ENTRY_LEFT - (ROW_WIDTH - ENTRY_WIDTH) / 2,
    );
    expect(page).not.toHaveBeenCalled();
  });

  it("leaves a row with no current entry at its start", () => {
    const { getByTestId } = render(<Row current="none" />);
    expect(getByTestId("row").scrollLeft).toBe(0);
  });
});
