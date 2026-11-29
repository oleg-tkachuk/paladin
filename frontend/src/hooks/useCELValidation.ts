// Live CEL filter validation hook.
//
// Calls the admin-plane CELService.Validate RPC with a debounced version
// of the operator's expression and exposes the result as a small state
// machine. Used by the lifecycle rule editor (`match` against Object),
// the bucket replication filter (against Object) and the event
// subscription editor (`filter` against EventEnvelope) to surface compile
// errors at edit-time instead of at apply-time.
//
// Behaviour:
//   - Empty expression short-circuits to "valid" — matches the backend
//     match-all sentinel (cel.Validate / cel.CompileFirstError).
//   - Debounced (default 350ms). Each new expression resets the timer,
//     and reads as "validating" until its own answer arrives: an answer
//     about an earlier expression is never shown for the current one, so
//     a form gating on it cannot accept text nobody checked.
//   - In-flight RPCs are cancelled by AbortController when the input
//     changes, so the UI never flashes stale results.
//   - ConnectError is caught and surfaced as `invalid` with the raw
//     message; transport failures look the same as compile failures
//     to the operator (both block submit).

import { useEffect, useRef, useState } from "react";
import { ConnectError } from "@connectrpc/connect";

import { celClient } from "@/lib/connect/client";

export type CELSchema =
  "Object" | "Collection" | "AuditLogEntry" | "EventEnvelope";

/** The schema an object filter compiles against: a lifecycle match, a replication filter. */
export const CEL_SCHEMA_OBJECT: CELSchema = "Object";

export type CELState =
  | { status: "idle" }
  | { status: "validating" }
  | { status: "valid" }
  | {
      status: "invalid";
      message: string;
      line?: number;
      column?: number;
    };

interface Options {
  debounceMs?: number;
}

/** A server answer, with the expression and schema it is about. */
interface Answer {
  expression: string;
  schema: CELSchema;
  state: CELState;
}

const DEFAULT_DEBOUNCE_MS = 350;

export function useCELValidation(
  expression: string,
  schema: CELSchema,
  opts?: Options,
): CELState {
  const debounceMs = opts?.debounceMs ?? DEFAULT_DEBOUNCE_MS;
  const isEmpty = expression.trim() === "";
  // answer only ever holds the latest RPC outcome, and what it is about.
  // The "empty → valid" short-circuit and the "not answered yet →
  // validating" state are derived at render-time below, so the effect never
  // calls setState synchronously (react-hooks/set-state-in-effect).
  const [answer, setAnswer] = useState<Answer | null>(null);
  // Track the latest in-flight request so we can ignore stale responses
  // even if the AbortController doesn't fire fast enough on the network.
  const reqIdRef = useRef(0);
  const abortRef = useRef<AbortController | null>(null);

  useEffect(() => {
    // Empty = valid (match-all). Cancel any in-flight RPC and bail —
    // the render-time return below picks up the empty case directly,
    // so no setState needed here.
    if (isEmpty) {
      abortRef.current?.abort();
      reqIdRef.current += 1;
      return;
    }

    const reqId = ++reqIdRef.current;
    const controller = new AbortController();
    abortRef.current?.abort();
    abortRef.current = controller;
    const settle = (state: CELState) =>
      setAnswer({ expression, schema, state });

    const timer = setTimeout(() => {
      celClient
        .validate({ schema, expression }, { signal: controller.signal })
        .then((resp) => {
          if (reqId !== reqIdRef.current) return; // stale
          if (resp.valid) {
            settle({ status: "valid" });
          } else {
            settle({
              status: "invalid",
              message: resp.message || "Invalid CEL expression.",
              line: resp.line > 0 ? resp.line : undefined,
              column: resp.column > 0 ? resp.column : undefined,
            });
          }
        })
        .catch((err: unknown) => {
          if (reqId !== reqIdRef.current) return; // stale
          // AbortError surfaces here on cancel; treat as a no-op so
          // the next iteration's "validating" state isn't overwritten
          // by "invalid: aborted".
          if (
            err instanceof DOMException &&
            (err.name === "AbortError" || err.code === DOMException.ABORT_ERR)
          ) {
            return;
          }
          if (err instanceof ConnectError) {
            settle({
              status: "invalid",
              message: err.rawMessage || err.message,
            });
            return;
          }
          settle({
            status: "invalid",
            message: err instanceof Error ? err.message : String(err),
          });
        });
    }, debounceMs);

    return () => {
      clearTimeout(timer);
      controller.abort();
    };
  }, [expression, schema, debounceMs, isEmpty]);

  // Render-time derivation: empty expression always reads as valid,
  // regardless of an answer carried over from a previous typing session
  // (the "user clears the input but the previous error still shows" bug);
  // any other expression reads as validating until its own answer arrives.
  if (isEmpty) return { status: "valid" };
  if (answer?.expression !== expression || answer.schema !== schema) {
    return { status: "validating" };
  }
  return answer.state;
}
