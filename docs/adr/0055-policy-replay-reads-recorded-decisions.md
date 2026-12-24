# ADR-0055: Policy replay reads recorded decisions, not the audit log

- **Status:** Accepted 2026-12-24. Specified in
  [specs/006-policy-replay](../../specs/006-policy-replay/spec.md); recording is
  implemented, replay is not.
- **Related:** [ADR-0004](0004-table-backed-audit-outbox.md) (the audit log's
  durability), [ADR-0016](0016-cedar-tenant-membership-isolation.md)
  (entities), [ADR-0040](0040-policy-history-kept-by-triggers.md) (policy
  history).

## Context

A policy author can check that a text compiles and simulate one request, but
not see what a change does to real callers. Replaying past decisions under a
candidate policy answers that, if the past inputs are known.

The audit log is the obvious source and does not hold them. It records
changes, not reads or issued download URLs, by design. An entry names an RPC
and a subject; it has no roles, scopes, principal kind, Cedar action, resource
attributes or decision. The default tenant policy decides on roles and on
upload size, so rebuilding these from today's state would guess at the
attributes that matter most.

## Decision

1. **The engine records what it decided on.** `Engine.IsAuthorized` hands its
   complete input and decision to a recorder. Replay evaluates that input
   through the same code.
2. **The record is separate from the audit log.** Other tables, retention and
   guarantees. The audit log is synchronous, complete and kept long; the
   decision record is buffered, sampled and kept 14 days.
3. **Recording never delays or fails a request.** The buffer is bounded and
   overflow is counted, not waited for.
4. **Counts are exact and inputs are sampled per group** of tenant,
   collection, principal, action and decision, so a rare caller is
   represented and a busy one does not set the table's size.
5. **A replay compares the candidate with the stored policy**, on the same
   inputs. The recorded decision verifies the method: under an unchanged
   policy it must come out again.
6. **The report states its coverage**: when recording began, what was not
   recorded, what was not replayed. It does not extrapolate from samples.
7. **Recording is off by default**, because it stores who reads what.

## Consequences

- There is no history before a deployment turns recording on.
- Paladin gains personal data it did not hold: reads, with addresses.
- Every authorized request pays for a map update; the budget is 10 µs at p99.
- A new input to the engine has to be added to the record, with a new
  `input_version`.
- The record cannot serve as an access log. It is incomplete on purpose.

## Alternatives considered

- **Replay the audit log as it is.** Available at once, over a year of
  entries, but blind to reads and downloads and wrong wherever roles, tags or
  objects changed since.
- **Add the inputs to the audit log and record reads there.** One store, but
  it puts a synchronous insert on every read (about 1.7 ms on the dev cluster,
  ADR-0004), buries the changes the trail is for, and reverses the documented
  choice that a download URL leaves no audit row.
- **Shadow evaluation.** Evaluate the candidate beside the stored policy on
  live traffic. Exact and stores no inputs, but the author waits days for each
  draft, and every request pays for a second evaluation. The recorder does not
  rule it out later.
- **Record every decision.** Simplest and complete, but at about 0.9 KB an
  input the table follows traffic, for no better answer to who is affected.
- **Run the replay as a long-running operation.** Needed only without a bound
  on inputs; sampling keeps a replay within one call.
