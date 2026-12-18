#!/usr/bin/env bash
# selfcheck.sh — every template in templates/ matches the server in flawed/,
# which has each flaw they look for.
#
# A template that never matches passes too: a typo in a path, a matcher that
# reads the wrong part, a nuclei upgrade that reads a DSL differently. So the
# stack gate runs this before it trusts a clean scan of the planes.
#
# Needs go and nuclei. NUCLEI_SELFCHECK_ADDR moves the fixture off its port.

set -euo pipefail

DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BACKEND="$(cd "$DIR/../../../.." && pwd)"
ADDR=${NUCLEI_SELFCHECK_ADDR:-127.0.0.1:18080}
work="$(mktemp -d "${TMPDIR:-/tmp}/nuclei-selfcheck.XXXXXX")"
pid=""
cleanup() {
    [ -n "$pid" ] && kill "$pid" 2>/dev/null || true
    rm -rf "$work"
}
trap cleanup EXIT

(cd "$BACKEND" && go build -o "$work/flawed" ./tests/api/security/nuclei/flawed)
"$work/flawed" -addr "$ADDR" &
pid=$!
for _ in $(seq 50); do
    curl -fsS -o /dev/null "http://$ADDR/debug/pprof/" 2>/dev/null && break
    sleep 0.1
done

nuclei -disable-update-check -no-interactsh -no-color -silent -jsonl -o "$work/found.jsonl" \
    -t "$DIR/templates" -u "http://$ADDR" \
    -var share_host=share.flawed.test -var admin_token=flawed >/dev/null

want=$(sed -n 's/^id: //p' "$DIR"/templates/*.yaml | sort -u)
got=$(sed -n 's/.*"template-id":"\([^"]*\)".*/\1/p' "$work/found.jsonl" 2>/dev/null | sort -u)
missing=$(comm -23 <(printf '%s\n' "$want") <(printf '%s\n' "$got"))
if [ -n "$missing" ]; then
    printf '!!! these templates did not match a server with the flaw they look for:\n%s\n' "$missing" >&2
    exit 1
fi
printf 'nuclei selfcheck: all %d templates match the flawed fixture\n' "$(printf '%s\n' "$want" | wc -l | tr -d ' ')"
