import { ConnectError, type Code } from "@connectrpc/connect";

/**
 * A failed call as the hooks pass it on: the server's sentence, and the code
 * that says whether it was a refusal or an outage.
 */
export class CallError extends Error {
  constructor(
    message: string,
    readonly code: Code,
    cause: unknown,
  ) {
    super(message, { cause });
    this.name = "CallError";
  }
}

/**
 * Normalises any thrown value into an Error with a clean message — a
 * ConnectError surfaces its `rawMessage` (the server detail without the
 * `[code]` prefix), everything else passes through or is stringified.
 *
 * Shared by the data hooks so a TanStack Query `queryFn` can `throw
 * normalizeError(err)` and have `query.error` already be a friendly Error.
 */
export function normalizeError(err: unknown): Error {
  if (err instanceof ConnectError)
    return new CallError(err.rawMessage, err.code, err);
  if (err instanceof Error) return err;
  return new Error(String(err));
}
