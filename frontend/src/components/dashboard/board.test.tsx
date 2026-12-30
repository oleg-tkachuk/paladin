import { act, fireEvent } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { render, screen } from "@/test/utils";
import { ALL_CLEAR, CHECKING, CheckState } from "@/lib/dashboard/checks";

import {
  Board,
  DASHBOARD_POLL_MS,
  useBoard,
  useCheck,
  useHeld,
  useVerdict,
} from "./board";
import { checkState, useBoardQuery } from "./useBoardQuery";

const h = vi.hoisted(() => ({ settings: vi.fn() }));
vi.mock("@/lib/connect/client", () => ({
  userSettingsClient: { getMine: h.settings, updateMine: h.settings },
}));

const read = vi.fn<() => Promise<number>>();

function Probe() {
  const q = useBoardQuery<number, readonly string[]>({
    queryKey: ["dashboard", "probe"],
    queryFn: read,
  });
  useCheck({
    id: "trash",
    state: checkState(q, (n) =>
      n > 0 ? CheckState.Attention : CheckState.Quiet,
    ),
    label: "probe",
    href: "/trash",
    updatedAt: q.updatedAt,
  });
  const { live, setLive } = useBoard();
  return (
    <>
      <p data-testid="read">
        {q.pending ? "pending" : (q.error?.message ?? "ok")} {String(q.data)}
      </p>
      <button onClick={() => setLive(!live)}>live</button>
      <button onClick={() => void q.retry()}>retry</button>
    </>
  );
}
function Verdict() {
  return <p data-testid="verdict">{useVerdict().text}</p>;
}
const board = (card = <Probe />) => (
  <Board expected={["trash"]}>
    <Verdict />
    {card}
  </Board>
);
// A tick past the interval, for the answer it brings to reach the screen.
const TICK_MS = 1;
const settle = (ms = 0) => act(() => vi.advanceTimersByTimeAsync(ms + TICK_MS));

beforeEach(() => {
  vi.useFakeTimers();
  read.mockReset().mockResolvedValue(0);
  h.settings.mockReset().mockRejectedValue(new Error("no settings"));
});
afterEach(() => vi.useRealTimers());

describe("Board", () => {
  it("is checking until its checks answer, then says what they add up to", async () => {
    render(board());
    expect(screen.getByTestId("verdict")).toHaveTextContent(CHECKING);
    await settle();
    expect(screen.getByTestId("verdict")).toHaveTextContent(ALL_CLEAR);
  });

  it("forgets a check whose card is gone", async () => {
    const { rerender } = render(board());
    await settle();
    rerender(board(<></>));
    expect(screen.getByTestId("verdict")).toHaveTextContent(CHECKING);
  });

  it("never says all clear over a check it could not read", async () => {
    read.mockRejectedValue(new Error("down"));
    render(board());
    await settle();
    expect(screen.getByTestId("verdict")).toHaveTextContent(
      "0 of 1 checks answered",
    );
  });
});

describe("a failed poll", () => {
  // The problem left the count while its card still showed it.
  it("keeps a known problem in the verdict", async () => {
    read.mockResolvedValue(3);
    render(board());
    await settle();
    expect(screen.getByTestId("verdict")).toHaveTextContent("probe");
    read.mockRejectedValue(new Error("down"));
    await settle(DASHBOARD_POLL_MS);
    expect(screen.getByTestId("verdict")).toHaveTextContent("probe");
  });

  it("does not keep a clean answer as one", async () => {
    render(board());
    await settle();
    read.mockRejectedValue(new Error("down"));
    await settle(DASHBOARD_POLL_MS);
    expect(screen.getByTestId("verdict")).toHaveTextContent("0 of 1");
  });
});

describe("a paused board", () => {
  function Shared({ value }: { value: number }) {
    const { live, setLive, release } = useBoard();
    return (
      <>
        <p data-testid="held">{useHeld(value, true)}</p>
        <button onClick={() => setLive(!live)}>live</button>
        <button onClick={release}>release</button>
      </>
    );
  }

  it("holds what others refresh until asked by hand", async () => {
    const ui = (n: number) => board(<Shared value={n} />);
    const { rerender } = render(ui(1));
    await settle();
    fireEvent.click(screen.getByText("live"));
    rerender(ui(2));
    expect(screen.getByTestId("held")).toHaveTextContent("1");
    fireEvent.click(screen.getByText("release"));
    expect(screen.getByTestId("held")).toHaveTextContent("2");
    rerender(ui(3));
    expect(screen.getByTestId("held")).toHaveTextContent("2");
    fireEvent.click(screen.getByText("live"));
    expect(screen.getByTestId("held")).toHaveTextContent("3");
  });

  it("opens paused where the reader left it so", async () => {
    render(board(), { preferences: { "console.pauseDashboard": true } });
    await settle();
    await settle(DASHBOARD_POLL_MS * 2);
    expect(read).toHaveBeenCalledTimes(1);
  });
});

describe("useBoardQuery", () => {
  // The dashboard was read once and stayed as it was for hours.
  it("asks again while live, and stops when paused", async () => {
    render(board());
    await settle();
    await settle(DASHBOARD_POLL_MS);
    expect(read).toHaveBeenCalledTimes(2);
    fireEvent.click(screen.getByText("live"));
    await settle(DASHBOARD_POLL_MS * 2);
    expect(read).toHaveBeenCalledTimes(2);
  });

  it("holds an error through the next attempt instead of blinking", async () => {
    read.mockRejectedValue(new Error("down"));
    render(board());
    await settle();
    expect(screen.getByTestId("read")).toHaveTextContent("down");
    read.mockReturnValue(new Promise(() => {}));
    fireEvent.click(screen.getByText("retry"));
    await settle();
    expect(read).toHaveBeenCalledTimes(2);
    expect(screen.getByTestId("read")).toHaveTextContent("down");
  });

  it("keeps the last answer beside a later failure, and drops the error once answered", async () => {
    read.mockResolvedValue(7);
    render(board());
    await settle();
    read.mockRejectedValue(new Error("down"));
    await settle(DASHBOARD_POLL_MS);
    expect(screen.getByTestId("read")).toHaveTextContent("down 7");
    read.mockResolvedValue(8);
    await settle(DASHBOARD_POLL_MS);
    expect(screen.getByTestId("read")).toHaveTextContent("ok 8");
  });
});
