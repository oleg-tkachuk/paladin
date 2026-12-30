// StorageMigrationStatus.state values (ADR-0015, ADR-0051), and what the
// console may do with a migration in each. Mirrors backend package migstate.

export const MIGRATION_PROVISIONING = "provisioning";
export const MIGRATION_MOVING = "moving";
export const MIGRATION_COMPLETED = "completed";
export const MIGRATION_CLEANED = "cleaned";
export const MIGRATION_ROLLING_BACK = "rolling_back";
export const MIGRATION_FAILED = "failed";

/**
 * States the console stops polling in: nothing changes there without an
 * operator. `completed` is one — what is left is the cleanup after its
 * retention, which the status shows only as `cleaned`.
 */
const SETTLED_STATES: ReadonlySet<string> = new Set([
  MIGRATION_COMPLETED,
  MIGRATION_CLEANED,
  MIGRATION_FAILED,
]);

/** Whether the console keeps polling a migration in state. */
export function migrationInFlight(state: string): boolean {
  return !SETTLED_STATES.has(state);
}

/**
 * States CancelTenantStorageMigration accepts (migstate.CancelTo): a
 * provisioning migration fails, a moving or completed one rolls back. The
 * server decides; this only offers the action where it can apply.
 */
const CANCELLABLE_STATES: ReadonlySet<string> = new Set([
  MIGRATION_PROVISIONING,
  MIGRATION_MOVING,
  MIGRATION_COMPLETED,
]);

/** Whether a migration in state can be cancelled. */
export function canCancelMigration(state: string): boolean {
  return CANCELLABLE_STATES.has(state);
}

/**
 * What the console says about StorageMigrationStatus.refused_collection: the
 * collection the bucket rules refused to bind back to the source, holding a
 * rollback back. Null while none is refused.
 */
export function migrationRefusalText(refusedCollection: string): string | null {
  if (!refusedCollection) {
    return null;
  }
  return `Collection "${refusedCollection}" cannot be bound to the source bucket again, so the rollback cannot start. The worker tries again from time to time; change what refuses it, then cancel again.`;
}

/** A state in words; one this console does not know is shown as it is spelled. */
export function migrationStateLabel(state: string): string {
  return STATE_LABEL[state] ?? state;
}

const STATE_LABEL: Readonly<Record<string, string>> = {
  [MIGRATION_PROVISIONING]: "Creating the bucket",
  [MIGRATION_MOVING]: "Moving objects",
  [MIGRATION_COMPLETED]: "Completed",
  [MIGRATION_CLEANED]: "Completed",
  [MIGRATION_ROLLING_BACK]: "Rolling back",
  [MIGRATION_FAILED]: "Failed",
};

/** How long the server keeps the old copies when no retention is named. */
export const DEFAULT_RETENTION_HOURS = 24;

/**
 * The retention typed, in whole hours: null when left blank, which is the
 * server's default, and undefined when it is no length of time. A 0 is
 * refused, since the server reads it as the default and not as "at once".
 */
export function parseRetentionHours(typed: string): number | null | undefined {
  const text = typed.trim();
  if (!text) return null;
  const hours = Number(text);
  return Number.isSafeInteger(hours * SECONDS_PER_HOUR) &&
    Number.isInteger(hours) &&
    hours >= 1
    ? hours
    : undefined;
}

export const SECONDS_PER_HOUR = 3600;

/** What a cancel does to a migration in state, for its confirmation. */
export function migrationCancelWarning(state: string): string {
  return state === MIGRATION_PROVISIONING
    ? "The dedicated bucket is not used yet: the migration fails at once and the tenant stays on its shared bucket."
    : "Every object already moved goes back to the shared bucket, and new uploads go there again. The migration then fails, and can be started again.";
}
