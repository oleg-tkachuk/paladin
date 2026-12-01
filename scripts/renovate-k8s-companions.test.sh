#!/usr/bin/env bash
# renovate-k8s-companions.test.sh — Renovate must not move a Kubernetes
# client companion apart from client-go.
#
# k8s.io/kube-openapi, k8s.io/utils and sigs.k8s.io/json carry no tags: a
# client-go release requires them at pseudo-versions, and go mod tidy raises
# them when client-go moves. Renovate updates indirect requirements here, and
# it proposed kube-openapi's newest commit, which already needs the next
# release's structured-merge-diff major; apimachinery stopped building.
#
# Every Kubernetes module a go.mod in the tree requires at a pseudo-version
# must be held by the renovate.json rule that disables them, and the rule must
# name no module the tree no longer requires.

set -euo pipefail

root=$(git rev-parse --show-toplevel)
cd "$root"
readonly RENOVATE_CONFIG="renovate.json"

# A Kubernetes module path, and a pseudo-version: vX.Y.Z-[pre.]<14-digit time>-<12 hex>.
readonly K8S_MODULE='^(k8s\.io|sigs\.k8s\.io)/'
readonly PSEUDO_VERSION='^v[0-9]+\.[0-9]+\.[0-9]+-([0-9a-z.]+\.)?[0-9]{14}-[0-9a-f]{12}$'

# pseudo_k8s <go.mod>...: the Kubernetes modules required at a pseudo-version.
pseudo_k8s() {
    local mod path version
    for mod in "$@"; do
        go mod edit -json "$mod" | jq -r '.Require[]? | "\(.Path) \(.Version)"'
    done | while read -r path version; do
        if [[ $path =~ $K8S_MODULE && $version =~ $PSEUDO_VERSION ]]; then
            echo "$path"
        fi
    done | sort -u
}

# The matcher, so a version it misreads cannot pass the check below.
for v in v0.0.0-20260721132016-d427ff9ee9ad v0.0.0-20250730193827-2d320260d730 v1.2.4-0.20260721132016-d427ff9ee9ad; do
    [[ $v =~ $PSEUDO_VERSION ]] || { echo "FAIL $v is a pseudo-version, not matched" >&2; exit 1; }
done
for v in v0.37.3 v6.4.2 v2.140.0 v0.38.0-beta.0; do
    if [[ $v =~ $PSEUDO_VERSION ]]; then
        echo "FAIL $v is a release, matched as a pseudo-version" >&2
        exit 1
    fi
done

mapfile -t mods < <(git ls-files '*go.mod')
mapfile -t required < <(pseudo_k8s "${mods[@]}")
mapfile -t held < <(jq -r '[.packageRules[] | select(.matchManagers == ["gomod"] and .enabled == false and ((.matchPackageNames // []) | any(test("^(sigs\\.)?k8s\\.io/"))))] | first | .matchPackageNames // [] | .[]' "$RENOVATE_CONFIG" | sort -u)

if [ "${#required[@]}" -eq 0 ]; then
    echo "FAIL no go.mod requires a Kubernetes module at a pseudo-version; the check reads nothing" >&2
    exit 1
fi

status=0
for m in "${required[@]}"; do
    if ! printf '%s\n' "${held[@]}" | grep -qxF "$m"; then
        echo "FAIL $m is required at a pseudo-version and Renovate would move it apart from client-go" >&2
        status=1
    fi
done
for m in "${held[@]}"; do
    if ! printf '%s\n' "${required[@]}" | grep -qxF "$m"; then
        echo "FAIL renovate.json holds $m, which no go.mod requires at a pseudo-version" >&2
        status=1
    fi
done
[ "$status" -eq 0 ] || exit 1
echo "ok   renovate holds the Kubernetes client companions: ${required[*]}"
