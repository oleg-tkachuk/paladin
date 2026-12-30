## release/v0.13.0 — event sinks reach public addresses and assigned Secrets only

- **HTTP, NATS, RabbitMQ and Kafka sinks no longer reach internal addresses**:
  private, loopback, link-local, shared and reserved ranges are refused when
  the connection is made, whatever name led there. If any of your subscriptions
  delivers inside the cluster or to a private network, list those networks
  before the upgrade, on both the admin plane and the dispatcher:

  ```yaml
  dispatcher:
    sinks:
      allowed_networks: ["10.96.0.0/12"]
  ```

  A Service is dialed at its ClusterIP and a headless one at its pods'
  addresses, so list the ranges your sinks need, as narrow as they allow. A
  Kafka or NATS cluster must be listed for every address it advertises. An
  egress proxy named by `HTTPS_PROXY` counts as a destination. SQS is not
  affected.
- **A `k8s:` reference reads only a Secret assigned to the subscription's
  tenant.** Annotate each Secret your sinks use with the ids of its tenants:

  ```bash
  kubectl -n <runtime_secrets.namespace> annotate secret <name> \
    paladin.io/sink-tenants=<tenant id>[,<tenant id>]
  ```

  Without the annotation its deliveries fail and are retried. Deliveries that
  ran out of attempts are queued again by `RedriveFailedDeliveries`.
