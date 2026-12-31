## release/v0.14.1 — the shipped overlays grant less

- The shipped overlays leave `rbac.secretReader.secretNames` empty. A name
  there is granted to every role, and the lists they carried let all of them
  read the `paladin_migrate` password. The chart derives each role's Secrets
  from its config. If your values copied the list, drop it; keep only a name no
  config field carries.
- New `traefik.planes.admin.onSharedHosts`, `true` by default. `false` drops
  the admin rule from `traefik.hosts`, so the plane is reachable only inside
  the cluster, where the console's session role dials it. The prod, staging and
  dev overlays set it.
- New `postgres.reaper.{user,existingSecret,key,namespace}`: the connection of
  the worker's and the dispatcher's cross-tenant jobs. Empty, as before, runs
  them as `paladin_migrate`, which owns the schema. The prod and staging
  overlays name `paladin-postgresql-reaper-user`: give `paladin_reaper` a LOGIN
  and that Secret before you install from them.
