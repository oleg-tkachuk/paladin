# Feature Specification: Policy Replay

**Feature Branch**: `006-policy-replay`

**Created**: 2026-12-24

**Status**: Draft, awaiting approval. Nothing here is implemented.

**Decision record**: [ADR-0055](../../docs/adr/0055-policy-replay-reads-recorded-decisions.md)

**Input**: "Replay a proposed Cedar policy over past decisions and show what it
would allow or deny."

Before saving a policy, its author runs it against the authorization decisions
Paladin made in the last days and sees which callers would lose access, which
would gain it, and which statement is responsible.

## Problem and goals

`PolicyService.Validate` says whether a policy compiles, and `SimulateAuthz`
answers for one principal, action and resource its author thought of. Neither
says what a change does to the callers a tenant really has, so a tightened
policy is tested in production.

Goals:

- Compare a candidate text for one policy layer with the stored one, over
  recorded decisions, without changing anything.
- Report every group of calls whose answer changes, in both directions, with
  the statement that decides.
- Evaluate exactly as the authorizer does: same built-in layer, same entities,
  same handling of evaluation errors.
- Say what the report does not cover. A replay that found nothing because it
  saw nothing must not read as "safe".

## Can the audit log be replayed?

The idea was to replay `audit_log`. Checked in the code, it cannot be done
faithfully, for two reasons.

**Most decisions are not in it.** All three planes wire the audit interceptor
with `recordReads = false`, so it skips every `NO_SIDE_EFFECTS` RPC, every
method named like a read, and the calls that issue a download URL
(`AuditSkips`, `backend/internal/middleware/audit.go`).
[security-model.md](../../docs/security-model.md) documents the last as
deliberate. A policy that cuts off downloads would replay with no change.

**An entry does not hold what Cedar was asked.** An entry describes an RPC;
Cedar decides on a principal, an action, a resource and a context.

| Cedar input | In an audit entry | Can it be rebuilt? |
| --- | --- | --- |
| `principal.subject`, `tenant_id` | yes | yes |
| `principal.roles`, `scopes` | no | No. Today's roles may differ from those of the call, and token scopes are not kept with the entry. |
| `principal.kind` | no | Only `capability` can be told, by `capability_id`. |
| action | the RPC procedure | Not in general: an RPC can ask several actions, or choose one by the request. |
| resource tenant, collection, key | the resource name, in several shapes | Partly |
| `state`, `size_bytes`, `content_type`, `tags`, bucket | no; for some RPCs a state image, read outside the decision | No. The object may have changed or gone since. |
| `context.ip`, `now` | yes, the entry's time | yes |
| `context.oauth_*`, `capability_op`, share link limits | no | No |
| the decision | no; only the error text of a failed call | No. `denied by policy` is one of several texts, and an RPC can fail after it was allowed. |

The default tenant policy decides on roles for every administrative and
deletion permit, and on `context.size_bytes` for uploads, so a replay of the
audit log would be a guess for the policies Paladin ships.

**So replay reads its own record.** The engine already holds the complete
input when it decides. This feature records that input at the decision, and
replays the record. The audit log keeps its purpose, contract and cost.

Consequence: **there is no history before recording is switched on.** The
first useful replay is some days later. Existing audit entries are not
converted: a report mixing exact and guessed answers would be trusted as if
all of it were exact.

## Non-goals

- Replaying the audit log, or adding reads to it.
- A compliance trail of reads. The record is sampled and short-lived.
- Enforcing a candidate in shadow mode on live traffic (see Alternatives in
  the ADR).
- Changing roles, scopes or capability caveats in a replay. Only the policy
  text varies.
- Replaying decisions no tenant policy can affect (see What is recorded).

## User stories

1. A tenant admin narrows `GetObject` to one role, runs a replay, and sees
   that a service account downloading from `exports` every night would be
   denied. They add a permit for it before saving.
2. A policy author adds a `forbid` on objects tagged `classified` and sees the
   users it affects, with example objects.
3. An author loosens a policy and sees which refused calls would now succeed,
   including one from a principal that should stay refused.
4. An author writes a rule that reads `resource.tags` without `has`, and sees
   that it fails on every upload, which the engine answers with a deny.
5. A platform admin changes a bucket policy and sees the effect in every
   tenant with a collection in that bucket.

## Design

```mermaid
flowchart LR
    call["RPC"] --> engine["Engine.IsAuthorized"]
    engine --> answer["allow / deny"]
    engine -- "input and decision,<br/>never blocks" --> rec["Recorder<br/>in memory, 1 min windows"]
    rec -- "counts and samples" --> db[("authz_decision_*")]
    draft["Candidate policy"] --> replay["ReplayPolicy"]
    db --> replay
    stored["Stored layers"] --> replay
    replay --> report["What changes, for whom,<br/>and what was not covered"]
```

### What is recorded

One hook in `Engine.IsAuthorized`, after the decision. It takes the values
the engine builds its entities from, not the entities: `Principal`,
`Resource`, `RequestContext` with the defaults the engine fills in (client
address, OAuth grant), and the operation the capability's caveats admitted.
Replay passes them through the same `buildEntities` and `buildContext`, so it
cannot drift from the authorizer.

Also kept: the decision, whether evaluation errored, and a hash of the policy
that decided, covering the built-in layer and the three stored ones.

Not recorded:

| Decision | Why |
| --- | --- |
| Resource without a tenant (backends, buckets, cross-tenant listings) | Only the built-in layer is evaluated for them, so no candidate can change them. |
| Per-row checks of a listing | One call can make a thousand. The listing's own check is recorded. |
| `ReadObjectPlacement` | It hides a field of a read that was already allowed. |
| Hypothetical decisions of `SimulateAuthz` and of a replay | No caller asked for them. The `InspectPolicy` check on the author is a real one and is recorded. |

Excluded calls are marked in the request's context where they are made, not
recognised by the recorder.

Calls refused before Cedar (capability caveats, tenant scoping, bucket gates)
and accesses that never ask it (share link redemption, public buckets) have
no decision to record, and no tenant policy changes them.

### Counts are exact, inputs are sampled

One row per decision would grow with traffic: an input is about 0.9 KB of
JSON. The recorder groups decisions by (tenant, collection, principal, action,
decision) and, for each one-minute window:

- counts **every** decision of the group;
- keeps at most `samples_per_group` (default 10) distinct inputs, chosen by a
  hash of the input so that which ones are kept does not depend on order.
  `context.now` is left out of the comparison; an input keeps the first and
  last time it was seen.

A principal that made one call in the window is therefore kept (up to the group
cap below), and one that made ten thousand costs ten rows. This is the property the report
needs: it answers "who is affected", and a rare caller matters as much as a
busy one.

Groups per tenant and window are capped too (`max_groups_per_tenant`, default
2000). Decisions past the cap are counted as not recorded and the report says
so.

### Recording never affects a request

- `Record` takes a lock-striped map entry and returns. It does no I/O and
  returns no error.
- The buffer is bounded. When it is full, decisions are counted as not
  recorded, never waited for.
- A background flush writes each window. A failed flush is retried with the
  next one while the buffer has room.
- A process that is killed loses its last window, at most a minute. That is
  acceptable here and would not be for the audit log (ADR-0004).

### Data model

Three tables, all partitioned by day and maintained by the existing
`PartitionMaintainer`:

- `authz_decision_groups`: `tenant_id`, `hour`, `collection`, `principal`,
  `action`, `decision`, `calls`. Replicas add to the same row.
- `authz_decision_inputs`: `id`, `tenant_id`, the same group columns,
  `backend_id`, `bucket_name`, `first_at`, `last_at`, `calls`, `errored`,
  `policy_hash`, `input_version`, `input` (jsonb). Append-only.
- `authz_recorder_coverage`: `hour`, `plane`, `tenant_id` (NULL for the
  recorder's own heartbeat), `not_recorded`. An hour with no heartbeat from a
  plane is an hour with no recording there, which is different from a quiet
  tenant.

Row-level security keys on the resource's tenant, the one whose policy
decided, as collections do. Purging a tenant deletes its rows; trashing it
does not.

`input_version` changes when the engine gains an input. A recorded input that
predates an attribute one of the policies reads is reported as undetermined.

### Replay

1. Check the candidate as saving it would: a text that does not compile is
   `INVALID_ARGUMENT`. Schema findings are returned as warnings.
2. Read the groups in the interval that the layer governs: the whole tenant
   for a tenant layer, one collection for a collection layer, and for a bucket
   layer the collections **now** bound to that bucket, in every tenant.
3. Read their inputs, newest first within a group, giving each group a share
   before any group gets more, up to `max_inputs`.
4. For each collection, compile two policy sets: the stored layers, and the
   same layers with the candidate in place of one.
5. Evaluate each input under both, at the time it was recorded. If either
   policy reads `context.now`, evaluate at the first and last time; differing
   answers make the input undetermined.
6. Group what changed and attribute it.

**The comparison is against the policy stored now**, not the recorded
decision, because the question is what saving the candidate changes. The
recorded decision checks the method: an input whose `policy_hash` equals the
current one must give the recorded decision again. One that does not is
counted in `unfaithful_inputs`, which should be zero; anything else is a bug
in recording or replay, and the report says not to rely on it.

A collection deleted since is skipped and counted: its policy is gone, so
there is nothing to compare with.

**Attribution.** cedar-go returns the statements that decided and their
position in the compiled text. The replay maps a position back to its layer
and line:

- newly denied by a `forbid`: that `forbid`, in the candidate;
- newly denied because nothing permits it: the `permit` that no longer
  applies, in the stored text;
- newly allowed: the `permit` that now matches;
- evaluation error: the statement and Cedar's message.

**Sampling is not hidden.** A changed group reports its exact number of
calls, the inputs replayed and how many of those changed ("8 of 10 samples").
The report never extrapolates to a number of affected calls.

### Cost

Measured on a 2.8 GHz cloud vCPU with the default tenant policy and an object
with two tags (scratch benchmark, one run):

| Step | Time |
| --- | --- |
| Build entities and evaluate one input | 39 µs |
| Serialise and hash one input, unoptimised | 7 µs |
| Compile one policy set | 0.4 ms |

100 000 inputs evaluated twice are about 8 s on one core, so a replay fits a
unary call within the admin listener's 30 s write timeout and needs no
long-running operation. The recorder's cost on the request path has a budget
of 10 µs at p99, checked by a benchmark before phase 1 merges.

Storage, estimated: a group busy in every window writes 14 400 rows a day, so
20 such groups over 14 days are about 4 million rows and 4–5 GB with indexes.

## API

One RPC on the existing `PolicyService` (admin plane):

```proto
// ReplayPolicy evaluates a candidate policy for one layer against recorded
// authorization decisions and reports what would change. Stores nothing.
rpc ReplayPolicy(ReplayPolicyRequest) returns (ReplayPolicyResponse) {
  option idempotency_level = NO_SIDE_EFFECTS;
}

message ReplayPolicyRequest {
  // The layer the candidate replaces: tenants/{id},
  // tenants/{id}/collections/{name} or storageBackends/{id}/buckets/{name}.
  string resource_name = 1;
  // The candidate text. Empty replays clearing the layer.
  string cedar_policy = 2;
  // Unset: the last 7 days.
  google.protobuf.Timestamp start_time = 3;
  google.protobuf.Timestamp end_time = 4;
}

message ReplayPolicyResponse {
  // Newly denied groups first, then by calls. Capped; see truncated_changes.
  repeated PolicyChange changes = 1;
  ReplayCoverage coverage = 2;
  // Schema findings on the candidate, as Validate returns them.
  repeated PolicyDiagnostic diagnostics = 3;
  int32 truncated_changes = 4;
}

message PolicyChange {
  PolicyChangeKind kind = 1;     // NEWLY_DENIED, NEWLY_ALLOWED
  string tenant_id = 2;
  string principal_subject = 3;
  string principal_kind = 4;
  string action = 5;
  string collection = 6;
  int64 calls = 7;               // exact, for the group in the interval
  int32 inputs_replayed = 8;
  int32 inputs_changed = 9;
  google.protobuf.Timestamp last_seen = 10;
  repeated PolicyStatementRef decided_by = 11; // layer, line, text, error
  repeated ReplayExample examples = 12;        // at most 3
}

message ReplayCoverage {
  // Earliest recorded decision in the interval. Unset: none.
  google.protobuf.Timestamp recorded_from = 1;
  int64 calls = 2;
  int64 calls_not_recorded = 3;
  int32 hours_without_recording = 4;
  int32 groups = 5;
  int32 groups_not_replayed = 6;
  int32 inputs_replayed = 7;
  int32 inputs_undetermined = 8;
  int32 inputs_skipped = 9;      // their collection no longer exists
  int32 unfaithful_inputs = 10;
  // The candidate reads per-object attributes, so listings would also drop
  // rows, which a replay does not show.
  bool filters_listings = 11;
}
```

`ReplayExample` carries the resource, client address, roles, time and the two
answers. With recording off, the call answers `FAILED_PRECONDITION` and names
the setting. An empty interval is an answer, with `recorded_from` unset.

## Platform integration

| Area | Behaviour |
| --- | --- |
| Authorization | The caller needs both `InspectPolicy` and `ReadAuditLog` on the tenant: the report shows policy text and who did what. A `policy.author` alone cannot replay. Another tenant, and any bucket layer, needs `platform.admin`. |
| Config | `features.authz_decision_log` (default off) turns recording on. `authz_decision_log.{retention, samples_per_group, max_groups_per_tenant}` and `limits.policy_replay.{max_inputs, max_concurrent}`. Defaults: 14 days, 10, 2000, 100 000, 2 per replica. |
| Console | A **Replay** tab beside the editor and test suite on `/policies`: the draft, an interval, the changes and a coverage line that is always visible. A changed group can be added to the test suite. Saving stays possible without a replay. |
| MCP | `paladin_replay_policy`, in the profiles that offer `paladin_simulate_authz`. It is a read; setting a policy stays denied. |
| SDKs | The generated method in Go and Python. |
| Metrics | Decisions recorded and not recorded, flush failures, replay duration, unfaithful inputs. |
| Audit, events | None: a replay changes nothing. |

## Security considerations

- **New personal data at rest.** The record shows who read which object, from
  which address, which Paladin does not store today. Hence off by default,
  14 days, tenant isolation in the database, and deletion with the tenant.
- **No credentials.** The inputs hold scopes and ids, never tokens. Object
  keys and tag values are stored as they are.
- **Wider sight for tenant admins.** `ReadAuditLog` shows changes today; with
  recording on, its holder with `InspectPolicy` also learns of reads. A tenant
  that does not want this can `forbid` either action.
- **Load.** A replay is bounded by `max_inputs`, `max_concurrent` and the
  request's deadline, and refuses with `RESOURCE_EXHAUSTED` beyond them. It
  compiles policies outside the authorizer's cache, so a candidate can never
  reach a live decision.

## Known limits

- A denied call stops there. If the candidate would allow it, checks the
  handler makes afterwards were never recorded and may still refuse.
- Callers react. A client that was refused and gave up shows as a few calls,
  however much it would use the access.
- A caller that made no call in the interval does not appear: a yearly job is
  invisible to a 14-day record.
- Roles are those of the call. A role granted or removed since is not
  reflected.
- A sampled input can miss a change that only affects some objects of a busy
  group.

## Acceptance criteria

- [ ] With an unchanged policy, a replay reports no change and
  `unfaithful_inputs = 0`, over traffic from the integration suites of all
  three planes.
- [ ] Removing the default policy's read permit reports each principal that
  read an object as newly denied, attributed to that permit.
- [ ] A `forbid` on a tag reports only the calls on objects that carried the
  tag when they were made, also after the tag was removed.
- [ ] A refused call the candidate permits is reported as newly allowed.
- [ ] A candidate that errors on evaluation is reported as newly denied, with
  the statement and Cedar's message.
- [ ] A candidate for a tenant, bucket and collection layer each composes with
  the other stored layers, including a frozen one.
- [ ] A candidate reading `context.now` gives the recorded time's answer, and
  undetermined where the two ends of a window differ.
- [ ] One call by a rare principal is reported beside a principal making
  10 000 calls in the same window.
- [ ] Turning recording off for an hour shows in `hours_without_recording`.
- [ ] A full buffer or an unreachable database changes no decision and no
  request's outcome, and shows in `calls_not_recorded` or the metrics.
- [ ] A tenant admin sees only its own tenant; a `policy.author` without
  `ReadAuditLog` is refused; a bucket layer needs `platform.admin`.
- [ ] Recording costs at most 10 µs at p99 on the request path.
- [ ] 100 000 inputs replay within 20 s on one vCPU.
- [ ] Purging a tenant leaves none of its rows; partitions past retention are
  dropped.
- [ ] A replay writes nothing: no policy version, no audit row, no cache entry.

## Rollout

One pull request each. Each is useful to merge alone.

1. **Record.** Extract evaluation from `IsAuthorized` into a function both
   paths call, add the recorder, tables, config and metrics. Off by default,
   on in `configs/compose.yaml`.
2. **Replay.** The RPC, SDK stubs, `cedar-authoring.md` and API.md.
3. **Use.** The console tab with a Playwright test, and the MCP tool.

Recording can start on the dev cluster after phase 1, so phase 2 meets real
data.

## Questions for approval

1. **A separate record instead of the audit log.** Recommended: yes. The
   alternative is a replay that covers changes only and guesses roles.
2. **Recording off by default.** Recommended: yes, since it stores who reads
   what. The cost is that a deployment has no history until it opts in.
3. **`ReadAuditLog` as the second permission.** Recommended: yes, over a new
   action that every stored tenant policy would lack.
