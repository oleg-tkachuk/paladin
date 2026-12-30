import { fireEvent, render, screen } from "@testing-library/react";
import Link from "next/link";
import { beforeEach, describe, expect, it, vi } from "vitest";

const h = vi.hoisted(() => ({ push: vi.fn() }));
vi.mock("next/navigation", () => ({ useRouter: () => ({ push: h.push }) }));

import { useLeaveGuard } from "./useLeaveGuard";

const followed = vi.fn((e: React.MouseEvent) => e.preventDefault());

function Page({ dirty }: { dirty: boolean }) {
  const guard = useLeaveGuard(dirty);
  return (
    <div>
      <Link href="/tenants?q=a#top" onClick={followed}>
        Tenants
      </Link>
      <Link href="/tenants" target="_blank" rel="noreferrer" onClick={followed}>
        New tab
      </Link>
      <a href="https://example.com/" onClick={followed}>
        Elsewhere
      </a>
      <p>pending: {guard.pending ?? "none"}</p>
      <button onClick={guard.leave}>Leave</button>
      <button onClick={guard.stay}>Stay</button>
    </div>
  );
}

const click = (name: string, init?: MouseEventInit) =>
  fireEvent.click(screen.getByText(name), init);

beforeEach(() => {
  h.push.mockClear();
  followed.mockClear();
});

describe("useLeaveGuard", () => {
  it("lets a link through while nothing is unsaved", () => {
    render(<Page dirty={false} />);
    click("Tenants");
    expect(followed).toHaveBeenCalledTimes(1);
    expect(screen.getByText("pending: none")).toBeInTheDocument();
  });

  it("holds a link, and follows it once told to leave", () => {
    render(<Page dirty />);
    click("Tenants");
    expect(followed).not.toHaveBeenCalled();
    expect(h.push).not.toHaveBeenCalled();
    expect(screen.getByText("pending: /tenants?q=a#top")).toBeInTheDocument();
    click("Leave");
    expect(h.push).toHaveBeenCalledWith("/tenants?q=a#top");
  });

  it("drops the link when told to stay", () => {
    render(<Page dirty />);
    click("Tenants");
    click("Stay");
    expect(h.push).not.toHaveBeenCalled();
    expect(screen.getByText("pending: none")).toBeInTheDocument();
  });

  it.each([
    ["a new tab's link", "New tab", undefined],
    ["another site's link", "Elsewhere", undefined],
    ["a link opened with a modifier", "Tenants", { metaKey: true }],
  ])("leaves %s alone", (_, name, init) => {
    render(<Page dirty />);
    click(name, init);
    expect(followed).toHaveBeenCalledTimes(1);
    expect(screen.getByText("pending: none")).toBeInTheDocument();
  });

  it("asks before the tab is closed, only while something is unsaved", () => {
    const view = render(<Page dirty />);
    // fireEvent answers false when the event's default was prevented.
    const unload = () =>
      fireEvent(window, new Event("beforeunload", { cancelable: true }));
    expect(unload()).toBe(false);
    view.rerender(<Page dirty={false} />);
    expect(unload()).toBe(true);
  });
});
