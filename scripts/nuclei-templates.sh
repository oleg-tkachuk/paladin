#!/usr/bin/env bash
# nuclei-templates.sh <dir> — check out nuclei's community templates, at the
# tag pinned here, into <dir>, and print the directory the scan reads.
#
# The stack gate's dast phase adds two of their directories, exposures and
# misconfiguration, to Paladin's own templates. A pinned tag, not whatever is
# newest: a template added upstream can fail a run nobody changed. A <dir>
# that already holds the pinned tag is used as it is.
#
# Sparse and shallow: the two directories are a few MB of a repository of
# several hundred.

set -euo pipefail

# renovate: datasource=github-tags depName=projectdiscovery/nuclei-templates
readonly NUCLEI_TEMPLATES_VERSION=v10.5.4
readonly REPO=https://github.com/projectdiscovery/nuclei-templates
readonly DIRS=(http/exposures http/misconfiguration)

dir=${1:?usage: nuclei-templates.sh <dir>}
stamp="$dir/.paladin-version"

if [ "$(cat "$stamp" 2>/dev/null)" != "$NUCLEI_TEMPLATES_VERSION" ]; then
    rm -rf "$dir"
    git -c advice.detachedHead=false clone --quiet --depth 1 --branch "$NUCLEI_TEMPLATES_VERSION" \
        --filter=blob:none --sparse "$REPO" "$dir" >&2
    git -C "$dir" sparse-checkout set "${DIRS[@]}" >&2
    printf '%s' "$NUCLEI_TEMPLATES_VERSION" >"$stamp"
fi
for d in "${DIRS[@]}"; do
    [ -d "$dir/$d" ] || {
        echo "!!! $REPO $NUCLEI_TEMPLATES_VERSION has no $d" >&2
        exit 1
    }
done
printf '%s\n' "$dir/http"
