import { act, fireEvent, render, screen } from "@testing-library/react";
import Link from "next/link";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const h = vi.hoisted(() => ({ push: vi.fn() }));
vi.mock("next/navigation", () => ({ useRouter: () => ({ push: h.push }) }));

import { watchTraversals } from "@/lib/navigation/traversals";

import { useGuardedRouter } from "./useGuardedRouter";
import { useLeaveGuard } from "./useLeaveGuard";

// As instrumentation-client.ts does, before any router listens.
watchTraversals();

const followed = vi.fn((e: React.MouseEvent) => e.preventDefault());

function Page({ dirty }: { dirty: boolean }) {
  const guard = useLeaveGuard(dirty);
  const router = useGuardedRouter();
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
      <button onClick={() => router.push("/tenants")}>Jump</button>
      <button onClick={() => router.push("/#top")}>Jump here</button>
      <p>pending: {guard.pending ? "yes" : "none"}</p>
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
    expect(screen.getByText("pending: yes")).toBeInTheDocument();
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

  it("holds a navigation made in code, and makes it once told to leave", () => {
    render(<Page dirty />);
    click("Jump");
    expect(h.push).not.toHaveBeenCalled();
    expect(screen.getByText("pending: yes")).toBeInTheDocument();
    click("Leave");
    expect(h.push).toHaveBeenCalledWith("/tenants");
  });

  it("lets a navigation in code through when it leaves nothing behind", () => {
    const view = render(<Page dirty />);
    click("Jump here");
    expect(h.push).toHaveBeenCalledWith("/#top");
    view.rerender(<Page dirty={false} />);
    click("Jump");
    expect(h.push).toHaveBeenLastCalledWith("/tenants");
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

describe("useLeaveGuard and the history", () => {
  // The browser's session history: jsdom has no Navigation API, and moves
  // through its own history in a task of its own.
  const routed = vi.fn();
  let entries: string[];
  let index: number;
  let api: EventTarget & { currentEntry: { index: number } };

  const show = () => {
    History.prototype.replaceState.call(
      window.history,
      null,
      "",
      entries[index],
    );
  };
  const changed = (navigationType: string) =>
    api.dispatchEvent(
      Object.assign(new Event("currententrychange"), { navigationType }),
    );
  const go = (delta = 0) => {
    index += delta;
    show();
    changed("traverse");
    window.dispatchEvent(new PopStateEvent("popstate"));
  };

  beforeEach(() => {
    entries = ["/buckets", "/policies#saved", "/policies", "/users"];
    index = 2;
    show();
    api = Object.defineProperty(new EventTarget(), "currentEntry", {
      get: () => ({ index }),
    }) as typeof api;
    vi.stubGlobal("navigation", api);
    vi.spyOn(window.history, "go").mockImplementation((d) => act(() => go(d)));
    routed.mockClear();
    window.addEventListener("popstate", routed);
  });
  afterEach(() => {
    window.removeEventListener("popstate", routed);
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it.each([
    ["back", -2, "/buckets"],
    ["forward", 1, "/users"],
  ])("takes a move %s back, and makes it once told to leave", (_, by, to) => {
    render(<Page dirty />);
    act(() => go(by));
    expect(window.location.pathname).toBe("/policies");
    expect(routed).not.toHaveBeenCalled();
    expect(screen.getByText("pending: yes")).toBeInTheDocument();
    click("Leave");
    expect(window.location.pathname).toBe(to);
    expect(routed).toHaveBeenCalledTimes(1);
    expect(screen.getByText("pending: none")).toBeInTheDocument();
  });

  it("stays, and asks again the next time", () => {
    render(<Page dirty />);
    act(() => go(-2));
    click("Stay");
    expect(window.location.pathname).toBe("/policies");
    act(() => go(-2));
    expect(screen.getByText("pending: yes")).toBeInTheDocument();
    expect(routed).not.toHaveBeenCalled();
  });

  it("lets a move within the page through", () => {
    render(<Page dirty />);
    act(() => go(-1));
    expect(routed).toHaveBeenCalledTimes(1);
    expect(screen.getByText("pending: none")).toBeInTheDocument();
  });

  it("follows the page when it rewrites its own address", () => {
    render(<Page dirty />);
    entries[index] = "/policies?target=a";
    show();
    changed("replace");
    act(() => go(-1));
    expect(window.location.search).toBe("?target=a");
    expect(screen.getByText("pending: yes")).toBeInTheDocument();
  });

  it("lets every move through while nothing is unsaved", () => {
    render(<Page dirty={false} />);
    act(() => go(-2));
    expect(window.location.pathname).toBe("/buckets");
    expect(routed).toHaveBeenCalledTimes(1);
  });

  it("lets a move through in a browser without the Navigation API", () => {
    vi.stubGlobal("navigation", undefined);
    render(<Page dirty />);
    act(() => window.dispatchEvent(new PopStateEvent("popstate")));
    expect(routed).toHaveBeenCalledTimes(1);
  });
});
