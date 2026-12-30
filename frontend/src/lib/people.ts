// Finding a person by what the console calls them. The audit log records a
// user's id, so a name typed there has to be turned into one first.

import type { User } from "@/gen/paladin/iam/v1/types_pb";
import { asciiLower } from "@/lib/cel";
import { isUuid } from "@/lib/resources/tenant-resolve";

/** The shortest text looked up as a name; less matches nearly everyone. */
const MIN_NAME_LENGTH = 2;

/** Whether a search may be a person's name rather than an id. */
export function mayBeName(text: string): boolean {
  const q = text.trim();
  return q.length >= MIN_NAME_LENGTH && !isUuid(q);
}

/** The users whose display name or login holds the text. */
export function peopleNamed(users: readonly User[], text: string): User[] {
  const q = asciiLower(text.trim());
  if (!q) return [];
  return users.filter((u) =>
    [u.displayName, u.subject].some((s) => asciiLower(s).includes(q)),
  );
}
