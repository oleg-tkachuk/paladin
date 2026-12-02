## release/v0.5.0 — the console edits a bucket's replication settings

- The bucket Replication tab turns replication on and off, picks the
  destination from the registered buckets and edits the filter, checked
  against the `Object` schema as it is typed. A save that leaves the bucket
  replicating with anything changed asks first, since the worker then queues
  every object of the bucket again; turning replication off asks too.
- A CEL field in the console (lifecycle match, replication filter, event
  subscription filter) reads as validating, and holds its form's submit,
  from each edit until the server has checked that text.
