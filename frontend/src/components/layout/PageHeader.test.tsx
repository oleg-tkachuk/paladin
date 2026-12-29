import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";

vi.mock("./Breadcrumbs", () => ({ Breadcrumbs: () => null }));
vi.mock("./ScopeBadge", () => ({ ScopeBadge: () => null }));

import { PageHeader } from "./PageHeader";

describe("PageHeader", () => {
  // Trash set its help tip inside the title, and lost the heading with it.
  it("keeps the page's name a heading when something sits beside it", () => {
    render(<PageHeader title="Trash" titleAside={<button>Help</button>} />);
    const heading = screen.getByRole("heading", { level: 1, name: "Trash" });
    expect(heading).not.toContainElement(
      screen.getByRole("button", { name: "Help" }),
    );
  });
});
