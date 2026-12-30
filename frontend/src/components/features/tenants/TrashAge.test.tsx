import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";

import { formatDate } from "@/lib/format/locale";
import {
  TrashRetention,
  retentionDays,
  trashAge,
  trashedAgo,
} from "./TrashAge";

const DAY = 24 * 60 * 60 * 1000;
const deleted = new Date("2026-09-01T12:00:00Z");
// What the server sends for a 30-day retention: deleted_at + 30d.
const eligible = new Date(deleted.getTime() + 30 * DAY);
const deletedAt = timestampFromDate(deleted);
const purgeEligibleAt = timestampFromDate(eligible);

describe("trashAge", () => {
  it("is null for a tenant that is not in the trash", () => {
    expect(trashAge(undefined, undefined, new Date())).toBeNull();
  });

  it("counts whole days in the trash", () => {
    const now = new Date(deleted.getTime() + 12 * DAY + 5 * 60 * 60 * 1000);
    const info = trashAge(deletedAt, purgeEligibleAt, now);
    expect(info?.days).toBe(12);
    expect(info?.pastRetention).toBe(false);
    expect(info?.daysLeft).toBe(18);
  });

  // The boundary is the server's purge_eligible_at, inclusive.
  it("turns past retention exactly at purge_eligible_at", () => {
    const before = trashAge(
      deletedAt,
      purgeEligibleAt,
      new Date(eligible.getTime() - 1),
    );
    expect(before?.pastRetention).toBe(false);
    expect(before?.daysLeft).toBe(1);

    const at = trashAge(deletedAt, purgeEligibleAt, eligible);
    expect(at?.pastRetention).toBe(true);
    expect(at?.daysLeft).toBeNull();
    expect(at?.days).toBe(30);
  });

  it("never marks a tenant when the server reported no retention", () => {
    const info = trashAge(
      deletedAt,
      undefined,
      new Date(deleted.getTime() + 400 * DAY),
    );
    expect(info?.pastRetention).toBe(false);
    expect(info?.daysLeft).toBeNull();
  });

  it("says how long ago, in days", () => {
    expect(trashedAgo(0)).toBe("today");
    expect(trashedAgo(1)).toBe("1 day ago");
    expect(trashedAgo(12)).toBe("12 days ago");
  });
});

describe("retention window", () => {
  const at = (days: number) => new Date(deleted.getTime() + days * DAY);
  const info = (now: Date) => trashAge(deletedAt, purgeEligibleAt, now)!;

  it("is the window's length in days", () => {
    expect(retentionDays(info(at(1)))).toBe(30);
  });

  it("is unknown when the server reported no retention", () => {
    const none = trashAge(deletedAt, undefined, at(1))!;
    expect(retentionDays(none)).toBeNull();
  });
});

describe("<TrashRetention>", () => {
  it("says until when the tenant is kept, with no countdown bar", () => {
    const { container } = render(
      <TrashRetention
        deletedAt={deletedAt}
        purgeEligibleAt={purgeEligibleAt}
        now={new Date(deleted.getTime() + 12 * DAY)}
      />,
    );
    expect(container).toHaveTextContent(`Keep until ${formatDate(eligible)}`);
    expect(container).toHaveTextContent("Retention ends in 18 days");
    expect(screen.queryByRole("progressbar")).toBeNull();
    expect(screen.queryByText("Past retention")).not.toBeInTheDocument();
  });

  it("marks a tenant past retention, and since when", () => {
    const { container } = render(
      <TrashRetention
        deletedAt={deletedAt}
        purgeEligibleAt={purgeEligibleAt}
        now={new Date(deleted.getTime() + 45 * DAY)}
      />,
    );
    expect(screen.getByText("Past retention")).toBeInTheDocument();
    expect(container).toHaveTextContent(`Ended ${formatDate(eligible)}`);
    expect(container).not.toHaveTextContent(/Keep until/);
  });

  it("says so when the server reported no retention", () => {
    render(
      <TrashRetention deletedAt={deletedAt} purgeEligibleAt={undefined} />,
    );
    expect(screen.getByText("No retention reported")).toBeInTheDocument();
  });
});
