# Runbook: object side effects failing

Covers `PaladinObjectSideEffectsFailing` in the backend chart's PrometheusRule
([`_alerts-operations.tpl`](../../backend/deploy/chart/templates/_alerts-operations.tpl),
`metrics.alerts.rules.objectSideEffectsFailing`).

| Fires when | Meaning |
|-----------|---------|
| any write an object's committed transition owed failed in the last 15m | The object changed state, but what the transition owes after its commit was not written. The RPC succeeded, so no other alert sees it. |

An object's transition commits first, and then writes what it owes; a
failure there is logged and the transition stands, since undoing a delivered
event would be worse. The `effect` label says which write:

- `version history` — a version row of a versioned bucket. The object's
  history is missing that version; it is not backfilled.
- `delete marker` — the marker a soft delete records in a versioned bucket.
- `quota usage` — the tenant's usage counter. It drifts until the quota
  reconciler corrects it ([quota-usage-drift.md](quota-usage-drift.md)).
- `storage cleanup` — the parts of a multipart upload whose completion
  failed. They stay in the bucket until its lifecycle rule removes them.

## Signal source

- `paladin_object_side_effect_failures_total{effect}` — counted by
  `objecth.LogSideEffect` in the api role, beside the log line. It exists
  only after it has moved once; the rule does not fire on its absence.

## Triage

1. **Which effect, and how often.**

   ```
   sum by (effect) (increase(paladin_object_side_effect_failures_total[1h]))
   ```

2. **Why.** Every failure is logged with the object and the error:

   ```
   kubectl --context=<ctx> -n paladin logs deploy/paladin-core-api --tail=5000 | grep 'object side effect not written'
   ```

   A database error on every line (a policy refusing the row, a missing
   column) is a defect in the write; one that comes and goes is the
   database.

## Mitigation

Fix the cause; the counter stops rising on the next write that succeeds.
What was missed is not written later: a missing version stays missing, and
quota waits for its reconciler.

## Escalation / notes

- `warning`: no request failed and no bytes are lost, but every failure is a
  gap a user can see, in the version history above all.
