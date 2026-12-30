"use client";

/**
 * A user's roles, edited in place. Roles the console does not offer — above
 * all platform.admin — are shown and kept as they are: the console can take a
 * role it offers away, but not one it would never grant.
 */

import { UserGroupIcon } from "@heroicons/react/24/outline";
import { Confirmation } from "@/components/ui/Confirmation";
import { useConfirmation } from "@/hooks/useConfirmation";
import { useEffect, useRef, useState } from "react";

import { Card, CardTitle, CardHeader, CardContent } from "@/components/ui/Card";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { useUserAdmin } from "@/hooks/useUserAdmin";
import { RoleOption } from "@/components/features/users/RoleOption";
import { ASSIGNABLE_ROLES } from "@/constants/roles";
import { T } from "@/lib/ui/typography";
import { USER_ROLES_ANCHOR } from "@/lib/userPath";

interface UserForRoles {
  name: string;
  roles: string[];
  resourceVersion: string;
}

function sameSet(a: readonly string[], b: readonly string[]): boolean {
  return a.length === b.length && a.every((r) => b.includes(r));
}

export function UserRolesCard({
  user,
  onChanged,
}: {
  user: UserForRoles;
  onChanged: () => void;
}) {
  const { busy, updateUser } = useUserAdmin();
  // Why the last save was refused, said beside the button that made it.
  const [refused, setRefused] = useState<string | null>(null);
  // Reached from the list's "Edit roles": the card is below the fold, and is
  // drawn after the browser looked for the anchor.
  const card = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (window.location.hash === `#${USER_ROLES_ANCHOR}`)
      card.current?.scrollIntoView();
  }, []);
  const [draft, setDraft] = useState<string[]>(user.roles);
  // A new read (after a save, or another operator's edit) resets the draft.
  const [readVersion, setReadVersion] = useState(user.resourceVersion);
  if (readVersion !== user.resourceVersion) {
    setReadVersion(user.resourceVersion);
    setDraft(user.roles);
  }

  const kept = user.roles.filter((r) => !ASSIGNABLE_ROLES.includes(r));
  const changed = !sameSet(draft, user.roles);

  function toggle(role: string) {
    setDraft((d) =>
      d.includes(role) ? d.filter((r) => r !== role) : [...d, role],
    );
  }

  // Confirmed beside the Save button, where it was pressed.
  const { shown: saved, confirm: confirmSaved } = useConfirmation();

  async function save() {
    setRefused(null);
    const res = await updateUser({
      name: user.name,
      resourceVersion: user.resourceVersion,
      roles: draft,
    });
    if (!res.ok) {
      setRefused(res.error || "The roles were not saved.");
      return;
    }
    confirmSaved();
    onChanged();
  }

  return (
    <Card ref={card} id={USER_ROLES_ANCHOR} className="scroll-mt-20">
      <CardHeader>
        <CardTitle className="text-sm font-semibold" icon={UserGroupIcon}>
          Roles
        </CardTitle>
        <p className={T.hint}>
          What the user may do, as Cedar policy reads it. Tokens already issued
          keep their roles until they expire.
        </p>
      </CardHeader>
      <CardContent className="space-y-4">
        {kept.length > 0 && (
          <div className="flex flex-wrap items-center gap-1.5">
            <span className={T.hint}>Kept as granted:</span>
            {kept.map((r) => (
              <Badge key={r} variant="outline" className="font-mono">
                {r}
              </Badge>
            ))}
          </div>
        )}

        <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
          {ASSIGNABLE_ROLES.map((role) => (
            <RoleOption
              key={role}
              role={role}
              checked={draft.includes(role)}
              onToggle={() => toggle(role)}
            />
          ))}
        </div>

        <div className="flex flex-wrap items-center justify-end gap-2">
          {refused ? (
            <p role="alert" className="mr-auto text-sm text-destructive">
              {refused}
            </p>
          ) : null}
          <Button
            variant="outline"
            disabled={!changed || busy}
            onClick={() => {
              setDraft(user.roles);
              setRefused(null);
            }}
          >
            Discard
          </Button>
          <Confirmation shown={saved}>Saved</Confirmation>
          <Button disabled={!changed || busy} onClick={() => void save()}>
            {busy ? "Saving…" : "Save roles"}
          </Button>
        </div>
      </CardContent>
    </Card>
  );
}
