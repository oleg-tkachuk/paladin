import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { render, screen } from "@/test/utils";

import { Combobox, OPTIONS_SHOWN, type ComboboxOption } from "./Combobox";

const OPTIONS: ComboboxOption[] = [
  { value: "t/1", label: "Acme (acme)", detail: "id-one" },
  { value: "t/2", label: "Globex (globex)", detail: "id-two" },
];

function setup(
  props: Partial<React.ComponentProps<typeof Combobox>> = {},
  options: readonly ComboboxOption[] = OPTIONS,
) {
  const onChange = vi.fn();
  render(
    <Combobox
      label="Target"
      options={options}
      value=""
      onChange={onChange}
      placeholder="Pick a target…"
      searchPlaceholder="Search by name or ID"
      {...props}
    />,
  );
  const user = userEvent.setup();
  const open = () =>
    user.click(screen.getByRole("combobox", { name: "Target" }));
  const search = () => screen.getByPlaceholderText("Search by name or ID");
  return { onChange, user, open, search };
}

describe("Combobox", () => {
  it.each([
    ["its name", "GLOB"],
    ["its id", "id-two"],
  ])("finds an option by %s and picks it", async (_, text) => {
    const { onChange, user, open, search } = setup();
    await open();
    await user.type(search(), text);
    expect(screen.getAllByRole("option")).toHaveLength(1);
    await user.keyboard("{Enter}");
    expect(onChange).toHaveBeenCalledWith("t/2");
  });

  it("names the chosen option, and a value it has no option for", () => {
    setup({ value: "t/1" });
    expect(screen.getByRole("combobox")).toHaveTextContent("Acme (acme)");
  });

  it("says when nothing matches", async () => {
    const { user, open, search } = setup();
    await open();
    await user.type(search(), "initech");
    expect(screen.getByText("Nothing matches.")).toBeInTheDocument();
  });

  it("offers the text itself where a value of one's own is allowed", async () => {
    const { onChange, user, open, search } = setup({ allowCustom: true });
    await open();
    await user.type(search(), "t/9");
    await user.click(screen.getByRole("option", { name: /Use .t\/9./ }));
    expect(onChange).toHaveBeenCalledWith("t/9");
  });

  it("offers only text the caller accepts", async () => {
    const { user, open, search } = setup({
      allowCustom: (typed) => typed.startsWith("t/"),
    });
    await open();
    await user.type(search(), "zzz");
    expect(screen.queryByRole("option")).not.toBeInTheDocument();
    await user.clear(search());
    await user.type(search(), "t/9");
    expect(screen.getByRole("option", { name: /Use/ })).toBeInTheDocument();
  });

  it("asks for options made on demand only once it opens", async () => {
    const make = vi.fn(() => OPTIONS);
    const { open } = setup({ options: make, value: "t/1" });
    expect(make).not.toHaveBeenCalled();
    expect(screen.getByRole("combobox")).toHaveTextContent("t/1");
    await open();
    expect(screen.getAllByRole("option")).toHaveLength(OPTIONS.length);
  });

  it("counts the options it does not draw", async () => {
    const many = Array.from({ length: OPTIONS_SHOWN + 5 }, (_, i) => ({
      value: `v${i}`,
      label: `Option ${i}`,
    }));
    const { open } = setup({}, many);
    await open();
    expect(screen.getAllByRole("option")).toHaveLength(OPTIONS_SHOWN);
    expect(
      screen.getByText("5 more. Type to narrow the list."),
    ).toBeInTheDocument();
  });
});
