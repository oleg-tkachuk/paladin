import userEvent from "@testing-library/user-event";
import { expect, it, vi } from "vitest";

import { render, screen } from "@/test/utils";

import { Segmented } from "./Segmented";

it("names each choice, says which is on, and hands back the one pressed", async () => {
  const onChange = vi.fn();
  render(
    <Segmented
      label="Show"
      options={[
        { value: "all", label: "All", count: 4 },
        { value: "tiles", label: "Tiles", icon: () => <svg /> },
        { value: "off", label: "Off", disabled: true, title: "Not yet" },
      ]}
      value="all"
      onChange={onChange}
    />,
  );
  expect(screen.getByRole("group", { name: "Show" })).toBeInTheDocument();
  expect(screen.getByRole("button", { name: "All 4" })).toHaveAttribute(
    "aria-pressed",
    "true",
  );
  expect(screen.getByRole("button", { name: "Off" })).toBeDisabled();
  await userEvent.click(screen.getByRole("button", { name: "Tiles" }));
  expect(onChange).toHaveBeenCalledWith("tiles");
});
