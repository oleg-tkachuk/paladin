## release/v0.14.1 — config and grants roll back with the release

- The serving pods mount `<fullname>-serving-config`, an ordinary ConfigMap: a
  failed migration no longer leaves the new config beside the old pods, and
  `helm rollback` restores it. `<fullname>-config` stays, as the migrate and
  bootstrap Jobs' hook copy; read the new one for what a pod runs on.
- The serving roles' Secret grants are ordinary Roles named
  `<fullname>-<role>-secret-reader`. The hook objects they replace,
  `<fullname>-secret-reader-<role>`, are tracked by neither Helm nor ArgoCD,
  so delete them once the new pods are up (`clusterrole,clusterrolebinding`
  with `rbac.secretReader.clusterWide`):

  ```bash
  for role in admin api dispatcher iam ingest mcp session worker; do
    kubectl -n paladin delete role,rolebinding \
      "paladin-core-secret-reader-$role" --ignore-not-found
  done
  ```

  Keep the ones ending in `-migrate` and `-bootstrap`: the Jobs use them.
- `terminationGracePeriodSeconds` defaults to 45. Shutdown takes up to 32s, and
  at 30 the kubelet cut the last requests off. If you raise
  `config.runtime.shutdown_timeout`, raise this with it.
- `traefik.backendTLS.enabled` has no default: unset, it follows
  `internalTLS.enabled` and `config.api.server.data.tls.enabled`. A value you
  set still wins.
- `config.worker.ops_url` and `config.dispatcher.ops_url` follow the release's
  name instead of assuming `paladin-core`.
- The `mcp` role's readiness probe asks `/readyz`, not liveness.
- `values-prod.yaml` and `values-staging.yaml` of both charts request what the
  roles use, and prod spreads each role over zones on its own. The spread uses
  `matchLabelKeys`, which Kubernetes before 1.27 ignores.
