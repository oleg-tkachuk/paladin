/**
 * How long a page waits for one read before it says so. A read with no
 * deadline can hang for as long as the connection does, with nothing on
 * screen to tell it from a slow one.
 */
export const READ_DEADLINE_MS = 15_000;
