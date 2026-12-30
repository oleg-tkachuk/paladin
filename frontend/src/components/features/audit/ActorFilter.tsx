"use client";

import { XMarkIcon } from "@heroicons/react/24/outline";

import { Button } from "@/components/ui/button";
import { usePeopleNamed } from "@/hooks/usePeopleNamed";
import { T } from "@/lib/ui/typography";
import { cn } from "@/lib/utils";

import { ActorName } from "./ActorName";

/** The one actor the log is narrowed to, by name, with the way back. */
export function ActorChip({
  subject,
  tenantId,
  onClear,
}: {
  subject: string;
  /** The actor's tenant, where it is known: a name is read in it. */
  tenantId: string;
  onClear: () => void;
}) {
  return (
    <span className="inline-flex min-w-0 max-w-full items-center gap-1 rounded-md border px-2 py-1 text-xs">
      <span className="text-muted-foreground">Actor:</span>
      <span className="min-w-0 truncate">
        <ActorName subject={subject} tenantId={tenantId} />
      </span>
      <button
        type="button"
        aria-label="Show every actor"
        onClick={onClear}
        className="grid size-6 shrink-0 place-items-center rounded text-muted-foreground hover:text-foreground pointer-coarse:size-11"
      >
        <XMarkIcon aria-hidden className="size-4" />
      </button>
    </span>
  );
}

/** People offered for one name; a longer list is a name to type more of. */
const PEOPLE_SHOWN = 5;

/**
 * The people a search may mean. The log records a user's id and the server
 * searches that, so a name finds nobody's entries until one is chosen here.
 */
export function PeopleNamed({
  text,
  onPick,
}: {
  text: string;
  onPick: (person: { subject: string; tenantId: string }) => void;
}) {
  const people = usePeopleNamed(text);
  if (people.length === 0) return null;
  const more = people.length - PEOPLE_SHOWN;
  return (
    <div
      role="group"
      aria-label="People by that name"
      className="flex flex-wrap items-center gap-2"
    >
      <span className={T.hint}>
        The log records people by id. Show what was done by:
      </span>
      {people.slice(0, PEOPLE_SHOWN).map((u) => (
        <Button
          key={u.userId}
          size="sm"
          variant="outline"
          title={u.userId}
          onClick={() => onPick({ subject: u.userId, tenantId: u.tenantId })}
        >
          {u.displayName || u.subject}
          {u.displayName && u.displayName !== u.subject ? (
            <span className={cn(T.hint, "font-normal")}>{u.subject}</span>
          ) : null}
        </Button>
      ))}
      {more > 0 ? (
        <span className={T.hint}>and {more} more: type more of the name</span>
      ) : null}
    </div>
  );
}
