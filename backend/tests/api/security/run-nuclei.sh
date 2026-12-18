#!/usr/bin/env bash
set -euo pipefail

# This script runs the nuclei DAST scan against the running planes, ingest and
# the console's origin, and fails on any finding.
# Requirements: nuclei (Brewfile; CI pins NUCLEI_VERSION).
#
# The templates are Paladin's own (nuclei/templates, see nuclei/README.md),
# plus nuclei's community exposure and misconfiguration templates when
# NUCLEI_COMMUNITY_TEMPLATES names a checkout of them
# (scripts/nuclei-templates.sh). The stack gate's dast phase runs this with
# both against the planes and ingest, after nuclei/selfcheck.sh has shown each
# own template still matches; the e2e gate runs it against the console's
# origin (front), where the session role and the console answer.
#
#   NUCLEI_TARGETS       the base URLs to scan, space-separated
#   NUCLEI_SHARE_HOST    share.public_url's host, for the share-origin template
#   NUCLEI_ADMIN_TOKEN   a platform-admin session for the admin plane, for
#                        credential-echo (the gate checks it opens
#                        ListBackends, so a stale one cannot pass unread)
#   NUCLEI_LOGIN_SUBJECT, NUCLEI_LOGIN_PASSWORD
#                        an account that signs in through the session role,
#                        for session-cookie (the e2e gate checks the sign-in)
#
# nuclei exits 0 with findings, so a non-zero exit is the scan failing, and
# the findings are read from its JSONL report.

DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd "$DIR/../../.." && pwd)"
OUTPUT_DIR="$PROJECT_ROOT/reports/security"
REPORT="$OUTPUT_DIR/nuclei-report.jsonl"
TEMPLATES="$DIR/nuclei/templates"
TARGETS=${NUCLEI_TARGETS:-"http://localhost:8083 http://localhost:8085 http://localhost:8090 http://localhost:8095"}
mkdir -p "$OUTPUT_DIR"
# A report left by an earlier run would pass for this one, or fail it.
rm -f "$REPORT"

args=(-disable-update-check -no-interactsh -no-color -silent -jsonl -o "$REPORT" -t "$TEMPLATES")
if [ -n "${NUCLEI_COMMUNITY_TEMPLATES:-}" ]; then
    args+=(-t "$NUCLEI_COMMUNITY_TEMPLATES/exposures" -t "$NUCLEI_COMMUNITY_TEMPLATES/misconfiguration"
        -severity "low,medium,high,critical")
fi
for t in $TARGETS; do args+=(-u "$t"); done
[ -n "${NUCLEI_SHARE_HOST:-}" ] && args+=(-var "share_host=$NUCLEI_SHARE_HOST")
[ -n "${NUCLEI_ADMIN_TOKEN:-}" ] && args+=(-var "admin_token=$NUCLEI_ADMIN_TOKEN")
[ -n "${NUCLEI_LOGIN_SUBJECT:-}" ] && args+=(-var "login_subject=$NUCLEI_LOGIN_SUBJECT")
[ -n "${NUCLEI_LOGIN_PASSWORD:-}" ] && args+=(-var "login_password=$NUCLEI_LOGIN_PASSWORD")

# nuclei skips a host it cannot reach and reports nothing for it, which reads
# as a clean scan. Every listener answers /readyz (the console with a redirect
# to its login page, which curl -f accepts).
for t in $TARGETS; do
    curl -fsS -o /dev/null --max-time 10 "$t/readyz" || {
        echo "!!! $t does not answer /readyz; nothing to scan there" >&2
        exit 1
    }
done

echo "Running Nuclei DAST scan against $TARGETS..."
nuclei "${args[@]}"

if [ -s "$REPORT" ]; then
    printf '!!! nuclei found %d issue(s); the report is %s\n' "$(wc -l <"$REPORT" | tr -d ' ')" "$REPORT" >&2
    if command -v jq >/dev/null 2>&1; then
        jq -r '"  " + .info.severity + "  " + ."template-id" + "  " + ."matched-at"' "$REPORT" >&2
    fi
    exit 1
fi
echo "Nuclei scan complete, nothing found. Report saved to $REPORT"
