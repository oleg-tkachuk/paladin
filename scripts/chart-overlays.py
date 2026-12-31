#!/usr/bin/env python3
"""Check that what each shipped overlay renders can actually run.

The other chart gates prove an overlay renders and passes its schema. Every
fault below rendered cleanly and passed them, and would have shown only on the
cluster:

  files   the config names a file and the pod that reads it mounts nothing
          there, so it exits at boot or, for a Job, fails the release;
  drains  a PodDisruptionBudget allows no eviction, so a node drain waits
          forever;
  oauth   the issuer, or the MCP resource, is on a host no route sends to the
          role serving it;
  access  a role may read another role's Secret, the admin plane answers on
          a public host, or a background job runs as the schema's owner;
  console the console overlay disagrees with the backend overlay beside it:
          plain http to a TLS plane, or a storage origin its CSP leaves out.

    python3 scripts/chart-overlays.py
"""

from __future__ import annotations

import json
import math
import os
import re
import shutil
import subprocess
import sys
from pathlib import Path
from urllib.parse import urlsplit

BACKEND = "backend/deploy/chart"
CONSOLE = "frontend/deploy/chart"
RELEASES = {BACKEND: "paladin-core", CONSOLE: "paladin-console"}
NAMESPACE = "paladin"
REQUIRED_VALUES = "ci/required-values.yaml"
BASE_VALUES = "values.yaml"

DATABASE_ROLES = {"api", "iam", "admin", "worker", "dispatcher", "ingest", "migrate", "bootstrap"}
CAPABILITY_ROLES = {"api", "iam", "admin"}
# Which roles read the file a config path names. A path the config grows that
# is not here fails the check, so the table cannot fall behind it.
FILE_READERS = {
    "api.server.data.tls": {"api"},
    "api.server.iam.tls": {"iam"},
    "admin.server.tls": {"admin"},
    "admin.health.ca_path": {"admin"},
    "auth.jwks_ca_path": {"api", "admin", "mcp", "session"},
    "auth.session_key_path": {"iam"},
    "auth.previous_session_public_key_paths": {"iam"},
    "capability.signing_key_path": CAPABILITY_ROLES,
    "capability.previous_public_keys": CAPABILITY_ROLES,
    "mcp.upstreams.tls": {"mcp"},
    "session.upstreams.tls": {"session"},
    "datastores.postgres.dsn": DATABASE_ROLES,
    "datastores.postgres.migrate_dsn": {"migrate", "worker", "dispatcher", "ingest"},
    "datastores.postgres.reaper_dsn": {"worker", "dispatcher", "ingest"},
    "datastores.postgres.replica.dsn": {"api", "iam", "admin", "worker", "dispatcher", "ingest"},
}
# Listeners whose certificate is read only when their tls.enabled is true.
SWITCHED_TLS = ("api.server.data.tls", "api.server.iam.tls", "admin.server.tls")
SSL_ROOT_CERT = re.compile(r"[?&]sslrootcert=([^&]+)")
HOST_RULE = re.compile(r"Host\(`([^`]+)`\)")
TOKEN_PATH = "/oauth/"
# The overlays of a cluster others can reach; local is one developer's.
SHARED_OVERLAYS = {"values-prod.yaml", "values-staging.yaml", "values-dev.yaml"}
REAPER_OVERLAYS = {"values-prod.yaml", "values-staging.yaml"}
# The roles that connect as the schema's owner, or may.
OWNER_ROLES = {"migrate", "bootstrap", "worker", "dispatcher", "ingest"}


def helm(chart: Path, overlay: Path) -> list[dict]:
    cmd = ["helm", "template", RELEASES[str(chart)], str(chart), "--namespace", NAMESPACE]
    # An overlay stands alone. The required values name a database of their own,
    # and beside prod's DSN they would replace the one being checked.
    required = chart / REQUIRED_VALUES
    if overlay.name != BASE_VALUES:
        cmd += ["-f", str(overlay)]
    elif required.exists():
        cmd += ["-f", str(required)]
    out = subprocess.run(cmd, capture_output=True, text=True)
    if out.returncode != 0:
        sys.exit(f"!!! {overlay} does not render\n{out.stderr}")
    return [d for d in to_json(out.stdout, "ea", "[.]") if d]


def to_json(text: str, *expr: str):
    out = subprocess.run(["yq", *expr[:-1], "-o=json", "-I=0", expr[-1], "-"],
                         input=text, capture_output=True, text=True, check=True)
    return json.loads(out.stdout)


def kind(docs: list[dict], *kinds: str) -> list[dict]:
    return [d for d in docs if d["kind"] in kinds]


def app_config(docs: list[dict]) -> dict:
    texts = [d["data"]["config.yaml"] for d in kind(docs, "ConfigMap") if "config.yaml" in d["data"]]
    if not texts:
        sys.exit("!!! the backend chart renders no config.yaml")
    return to_json(texts[0], ".")


def at(config: dict, path: str):
    for key in path.split("."):
        config = (config or {}).get(key)
    return config


def files(node, path: str = "") -> list[tuple[str, str]]:
    """Every (config path, file) the config names."""
    if isinstance(node, dict):
        return [f for k, v in node.items() for f in files(v, f"{path}.{k}" if path else k)]
    if isinstance(node, list):
        return [f for v in node for f in files(v, path)]
    if isinstance(node, str):
        if node.startswith("/"):
            return [(path, node)]
        if m := SSL_ROOT_CERT.search(node):
            return [(path, m[1])]
    return []


def file_problems(docs: list[dict], config: dict) -> list[str]:
    problems = []
    mounts = {}
    for d in kind(docs, "Deployment", "Job"):
        pod = d["spec"]["template"]
        mounts[pod["metadata"]["labels"]["app.kubernetes.io/component"]] = [
            m["mountPath"].rstrip("/") + "/" for m in pod["spec"]["containers"][0].get("volumeMounts") or []]
    for path, file in files(config):
        entry = next((p for p in FILE_READERS if path == p or path.startswith(p + ".")), None)
        if entry is None:
            problems.append(f"config.{path} names the file {file}, and FILE_READERS does not say who reads it")
            continue
        if entry in SWITCHED_TLS and not at(config, entry)["enabled"]:
            continue
        for role in sorted(FILE_READERS[entry] & mounts.keys()):
            if not any(file.startswith(m) for m in mounts[role]):
                problems.append(f"{role} reads {file} (config.{path}) and mounts nothing there")
    return problems


def pods(value, replicas: int) -> int:
    """An absolute or percentage budget in pods; Kubernetes rounds both up."""
    if isinstance(value, str) and value.endswith("%"):
        return math.ceil(replicas * int(value[:-1]) / 100)
    return int(value)


def drain_problems(docs: list[dict]) -> list[str]:
    problems = []
    replicas = {d["metadata"]["name"]: d["spec"].get("replicas") for d in kind(docs, "Deployment")}
    replicas |= {d["spec"]["scaleTargetRef"]["name"]: d["spec"]["minReplicas"]
                 for d in kind(docs, "HorizontalPodAutoscaler")}
    for d in kind(docs, "PodDisruptionBudget"):
        name, spec = d["metadata"]["name"], d["spec"]
        n = replicas[name]
        if "minAvailable" in spec:
            evictable = n - pods(spec["minAvailable"], n)
        else:
            evictable = pods(spec.get("maxUnavailable") or 0, n)
        if evictable < 1:
            problems.append(f"the PodDisruptionBudget of {name} allows no eviction at {n} replicas")
    return problems


def routed(docs: list[dict], url: str, service: str, path: str = "") -> bool:
    """Whether a route on url's host, naming path, goes to that Service."""
    host = urlsplit(url).hostname
    return any(
        host in HOST_RULE.findall(r["match"]) and path in r["match"] and r["services"][0]["name"] == service
        for d in kind(docs, "IngressRoute") for r in d["spec"]["routes"])


def issuer_problems(docs: list[dict], config: dict) -> list[str]:
    problems = []
    release = RELEASES[BACKEND]
    issuer = at(config, "auth.issuer") or ""
    if at(config, "auth.oauth.enabled") and not routed(docs, issuer, f"{release}-iam", TOKEN_PATH):
        problems.append(f"no route sends {TOKEN_PATH} on the issuer's host ({issuer}) to the iam role")
    if at(config, "mcp.oauth.enabled"):
        resource = at(config, "mcp.oauth.resource_url")
        if not routed(docs, resource, f"{release}-mcp"):
            problems.append(f"no route sends the MCP resource {resource} to the mcp role")
        server = at(config, "mcp.oauth.authorization_server") or {}
        if server.get("issuer") != issuer:
            problems.append(f"mcp.oauth.authorization_server.issuer is {server.get('issuer')}, not auth.issuer {issuer}")
        for endpoint in ("authorization_endpoint", "token_endpoint"):
            if not str(server.get(endpoint)).startswith(f"{issuer}{TOKEN_PATH}"):
                problems.append(f"mcp.oauth.authorization_server.{endpoint} {server.get(endpoint)} is not the issuer's")
    return problems


def access_problems(docs: list[dict], config: dict, overlay: str) -> list[str]:
    problems = []
    owner = at(config, "datastores.postgres.migrate_password_secret") or {}
    for d in kind(docs, "Role", "ClusterRole"):
        role = d["metadata"]["labels"].get("app.kubernetes.io/component")
        names = {n for r in d.get("rules") or [] for n in r.get("resourceNames") or []}
        if owner.get("name") in names and role not in OWNER_ROLES:
            problems.append(f"{role} may read the schema owner's password")
    if overlay in SHARED_OVERLAYS and any(
            r["services"][0]["name"] == f"{RELEASES[BACKEND]}-admin"
            for d in kind(docs, "IngressRoute") for r in d["spec"]["routes"]):
        problems.append("the admin plane has a public route")
    if overlay in REAPER_OVERLAYS and not at(config, "datastores.postgres.reaper_dsn"):
        problems.append("no reaper_dsn: the cross-tenant jobs run as the schema's owner")
    return problems


def console_problems(backend: list[dict], config: dict, console: list[dict]) -> list[str]:
    problems = []
    pod = kind(console, "Deployment")[0]["spec"]["template"]["spec"]
    env = {e["name"]: e.get("value", "") for e in pod["containers"][0]["env"]}
    iam_tls = at(config, "api.server.iam.tls.enabled")
    want = "https" if iam_tls else "http"
    if urlsplit(env["PALADIN_IAM_URL"]).scheme != want:
        problems.append(f"the console dials {env['PALADIN_IAM_URL']}, and the backend's iam listener speaks {want}")
    # The CA's Secret holds the planes' private key too.
    for v in pod.get("volumes") or []:
        if "secret" in v and [i["key"] for i in v["secret"].get("items") or []] != ["ca.crt"]:
            problems.append(f"the console's volume {v['name']} mounts more of its Secret than ca.crt")
    origins = env["PALADIN_STORAGE_ORIGINS"].split(",")
    for name, b in at(config, "storage.backends").items():
        public = b.get("public_endpoint")
        if public and public.rstrip("/") not in origins:
            problems.append(f"the console's storageOrigins leave out {public}, backend {name}'s public_endpoint")
    consent = at(config, "auth.oauth.consent_url")
    if consent and not routed(console, consent, RELEASES[CONSOLE]):
        problems.append(f"no route sends the consent page {consent} to the console")
    return problems


def main() -> int:
    root = subprocess.run(["git", "rev-parse", "--show-toplevel"], capture_output=True, text=True, check=True)
    os.chdir(root.stdout.strip())
    for tool in ("helm", "yq"):
        if not shutil.which(tool):
            sys.exit(f"!!! {tool} is not installed; the overlays went unchecked")
    failed = 0
    overlays = sorted(Path(BACKEND).glob("values*.yaml"))
    for overlay in overlays:
        docs = helm(Path(BACKEND), overlay)
        config = app_config(docs)
        problems = file_problems(docs, config) + drain_problems(docs) + issuer_problems(docs, config)
        problems += access_problems(docs, config, overlay.name)
        beside = Path(CONSOLE) / overlay.name
        console = helm(Path(CONSOLE), beside)
        problems += drain_problems(console) + console_problems(docs, config, console)
        for p in problems:
            print(f"!!! {overlay.name}: {p}", file=sys.stderr)
        failed += len(problems)
    if failed:
        return 1
    print(f"{len(overlays)} overlays: every file read is mounted, every budget lets a drain through, "
          f"OAuth hosts are routed, no role reads a Secret it has no use for, the console agrees with its backend")
    return 0


if __name__ == "__main__":
    sys.exit(main())
