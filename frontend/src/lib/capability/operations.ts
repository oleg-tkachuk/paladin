/** The operations that only read. Any other changes data or hands it out. */
const READ_OPERATIONS: ReadonlySet<string> = new Set(["get", "list"]);

/** Whether a capability's operation does more than read. */
export function doesMoreThanRead(operation: string): boolean {
  return !READ_OPERATIONS.has(operation);
}
