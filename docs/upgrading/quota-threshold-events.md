## release/v0.11.0 — a tenant is told when a quota is running out

- A new worker job, `quota_alerts`, emits `paladin.quota.threshold_reached`
  when a tenant's or a bucket's usage reaches 80, 90 or 100 % of a cap. It is
  on by default. Event subscriptions with an empty filter receive the event;
  one that should not can filter on `type`.
- The first run after the upgrade announces every quota already past a
  threshold, once.
- `worker.jobs.quota_alerts.thresholds` changes the percents, and
  `worker.jobs.quota_alerts.interval: 0` turns the job off. Migration 167 adds
  its table, `quota_alerts`.
