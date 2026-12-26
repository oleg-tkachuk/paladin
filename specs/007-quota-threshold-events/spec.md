# Feature Specification: Quota Threshold Events

**Feature Branch**: `007-quota-threshold-events`

**Created**: 2026-12-26

**Status**: Approved 2026-12-26. Implementation follows in its own pull request.

**Input**: "A tenant learns that a quota is running out before uploads are
refused."

When a tenant's or a bucket's usage reaches 80, 90 or 100 % of a cap, Paladin
emits one `paladin.quota.threshold_reached` event through the event
subscriptions the tenant already has.

## Problem and goals

A full quota is first noticed as a refused upload: `QuotaSoftCheck` answers
`RESOURCE_EXHAUSTED`. The usage is visible earlier only to someone who looks,
through `GetQuota`, the tenant's quota page or the platform dashboard. The only
quota event, `paladin.quota.set`, reports a change of the caps, not of the
usage.

Goals:

- One event when usage reaches a threshold of a cap, for both quota scopes and
  all four upload caps.
- No repeats while usage stays there, and none lost when a process dies.
- No added work or failure mode on the upload path.

Non-goals:

- Changing when an upload is refused.
- Email, chat or console notifications. An event subscription delivers to HTTP,
  NATS, SQS, Kafka or RabbitMQ, and the receiver decides whom to tell.
- Thresholds per tenant or per quota. They are one deployment setting.
- An event when usage falls again (see Decisions).
- `max_share_links_active` and tenant budgets. The first refuses links, not
  uploads, and has no usage counter in the quota row; the second is money, with
  its own service.

## User stories

1. A tenant admin subscribes a webhook with
   `type == "paladin.quota.threshold_reached"` and hears at 80 % of the storage
   cap, in time to delete data or ask for more.
2. An on-call engineer subscribes with
   `kind == "quota" && severity_level >= 50` and is paged only when a cap is
   reached.
3. A platform admin lowers a cap so that usage is past 90 % of it, and the tenant
   is told without uploading anything.
4. The owner of a shared bucket hears that the bucket, filled by several
   tenants, is running out.

## The event

| Field | Value |
| --- | --- |
| `type` | `paladin.quota.threshold_reached` |
| `resource_name` | as in `paladin.quota.set`: `tenants/{id}/quota` or `tenants/{owner}/buckets/{backend}/{bucket}/quota` |
| `tenant_id` | the quota's tenant; for a bucket quota, the bucket's owner |
| `actor_subject` | empty: usage reached it, not a caller |

Payload:

| Key | Value |
| --- | --- |
| `tenant_id`, `scope` | as in `paladin.quota.set`; `scope` is `tenant` or `bucket` |
| `backend_id`, `bucket_name` | bucket scope only |
| `cap` | `max_total_bytes`, `max_object_count`, `max_bytes_per_day` or `max_objects_per_day` |
| `threshold_percent` | the threshold reached, e.g. `90` |
| `used`, `limit` | the usage and the cap when it was checked |
| `day` | per-day caps only: the UTC day, `2026-12-26` |
| `severity` | `critical` at 100, `warning` below |

The dispatcher already reads `severity` from a payload, so filters on
`severity_level` work without a change to it. `threshold_percent` is not a
filter variable; a receiver that wants only some thresholds reads the payload.

The event is not an opt-in class: a subscription with an empty filter receives
it. There are at most three per cap and climb, unlike charges or the audit
mirror, which are one per call.

## Design

```mermaid
flowchart LR
    up["Uploads, deletes,<br/>SetQuota, reconciler"] --> q[("quotas<br/>bucket_quotas")]
    q -- "every minute" --> job["quota_alerts<br/>worker job"]
    job <--> state[("quota_alerts<br/>last threshold announced")]
    job -- "same transaction" --> out[("event_outbox")]
    out --> disp["dispatcher"] --> sink["Tenant's sinks"]
```

### Where a threshold is detected

A new leased worker job, `quota_alerts`, compares the quota rows with their caps
every minute. The upload path is not touched.

Detecting it where the upload is charged was considered and rejected:

- **It would miss crossings.** Uploads completed by a storage event or by the
  reconciler are not charged there; `quota_reconciler` adds them later. A cap
  lowered by `SetQuota` crosses a threshold with no upload at all.
- **It is the wrong place to be exact.** That charge runs after the upload has
  committed and its errors are deliberately ignored, so an event written there
  could be lost.
- **It costs every upload** a comparison and, near a threshold, a second write.

The job reads one row per tenant and per bucket that has a quota, so its cost
follows the number of quotas, not the traffic.

### When an event is emitted

For each cap of each quota, the job finds the highest configured threshold that
usage has reached and compares it with the last one announced:

| Case | Result |
| --- | --- |
| Higher than the last announced | One event, for the highest only. A jump from 70 to 100 % is one event, not three. |
| The same | Nothing |
| Usage fell at least 5 points below the last announced | No event; the record drops to the threshold still reached, so the next climb is announced again. The 5 points stop a tenant hovering at 80 % from being told repeatedly. |
| A new UTC day, per-day caps | The record starts empty |
| No cap, or a cap of 0 | Never an event. 0 forbids uploads by intent, and `paladin.quota.set` announced it. |

A per-day counter is reset by `quota_reconciler`, up to 15 minutes after
midnight, or by the day's first upload. Until then the row holds yesterday's
usage, so the job reads a counter last reset before today as 0.

A trashed tenant is skipped: its events would wait for a restore and arrive
stale. After a restore it is checked again.

### State

One table, `quota_alerts`: `quota_id`, `cap`, `tenant_id` (the recipient),
`threshold_percent`, `day` (per-day caps), `announced_at`, with one row per
`(quota_id, cap)`. It carries tenant row-level security like `quotas`, goes with
its tenant by cascade, and the job removes rows whose quota or cap is gone.

It is not a column on `quotas`, because every update there moves
`resource_version` and would fail a concurrent `SetQuota`.

The record and the event are written in one transaction (ADR-0003). The write
is conditional on the record being lower than the new threshold, so a second
worker that runs the same check emits nothing. Each cap has its own transaction:
one failure delays that event to the next tick and no other.

### Configuration and operations

| Key | Default | Meaning |
| --- | --- | --- |
| `worker.jobs.quota_alerts.interval` | `1m` | `0` turns the job off |
| `worker.jobs.quota_alerts.thresholds` | `[80, 90, 100]` | Whole percents from 1 to 100, ascending, no repeats |

90 % is what the console already calls near the limit; 80 % is its default for
budgets.

The job reports in the `paladin_worker_*` series, and a counter gives events
emitted by scope, cap and threshold, without a tenant label.

On the first run after an upgrade, every quota already past a threshold is
announced once. The upgrade note says so.

## Known limits

- **100 % is not the moment of refusal.** An upload is refused when usage plus
  its own size passes the cap, and byte caps allow 10 % over. A large upload can
  be refused at 85 %, and small ones still pass at 100 %.
- **A fast climb outruns the warning.** A tenant that goes from 70 % to full
  within a minute gets one event, possibly after its first refusal.
- **The event is as fresh as the usage.** Uploads completed by a storage event
  or the reconciler, and object deletes, reach the counters with
  `quota_reconciler`, within 15 minutes by default.
- **Only the owner of a shared bucket is told.** Other tenants on it can be
  refused without a warning; the bucket's usage is not theirs to receive.
- **A tenant with no subscription hears nothing.**

## Acceptance criteria

- [ ] Usage passing 80, 90 and 100 % on separate ticks gives exactly three
  events, for each of the four caps, in both scopes.
- [ ] Usage passing all three between two ticks gives one event, for 100.
- [ ] Ticks with unchanged usage, and two workers running the same tick, emit
  nothing more.
- [ ] Usage that moves between 78 and 81 % is announced once; falling to 75 %
  and returning to 80 % is announced twice.
- [ ] Lowering a cap announces the threshold it crosses; raising it allows a
  later climb to be announced.
- [ ] A per-day cap announced yesterday is announced again today, and
  yesterday's counter, not yet reset, announces nothing after midnight.
- [ ] An absent cap and a cap of 0 never emit.
- [ ] A bucket's event reaches the bucket's owner and no other tenant.
- [ ] If recording the event fails, the record is not kept, and the next tick
  emits it.
- [ ] A trashed tenant gets no event; purging it leaves no `quota_alerts` row.
- [ ] `resource_version` of a quota does not change when an event is emitted.
- [ ] A subscription filtered on `severity_level >= 50` receives only the
  100 % event.

## Rollout

One pull request: the migration, the job, configuration with chart values, the
metric, the tests above, and documentation (`event-delivery-dedup.md`,
`ops-housekeeping.md`, `observability.md`, an upgrade note, an example filter in
the console's subscription dialog). No proto or SDK change.

## Decisions

Approved with the specification:

- **On by default, at 80, 90 and 100 %, for the whole deployment.** Per-tenant
  thresholds would need a proto field and console controls; they can be added
  later without changing the event.
- **Bucket quotas are included**, announced to the bucket's owner.
- **No event when usage falls back.** A receiver that must close an alert reads
  `GetQuota`. A `threshold_cleared` event can be added later from the same
  record.
