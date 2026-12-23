#!/usr/bin/env bash
# verify-stack.sh — run every gate that needs a live Paladin stack.
#
# Boots frontend/tests/e2e/docker-compose.test.yaml once, asserts the planes
# are ready, and drives its suites against it: the RPC-surface gate, the Go
# admin e2e tests, the S3 conformance suite (against the stack's MinIO),
# dev-bootstrap.sh, the SDK scenarios and the nuclei scan of every plane. Invoked as `task backend:test:stack` (which builds the
# backend image first) or `verify-deep` (which adds the Postgres-backed
# integration suites in front).
#
# What they have in common is that none of them ran. Each was reachable only by
# typing a recipe out of its own header comment, and every one of them rotted
# for it: the e2e suite stopped compiling, the surface gate spent its life
# t.Skip-ing, the conformance suite had no endpoint to conform to, the
# readiness smoke test was filtered out of the only run that had a stack, and
# this bootstrap script was calling a proto package that had not existed for
# months. `task backend:go:test:tagged:compile` catches the first of those in
# seconds; it cannot catch any of the rest, because a suite that builds and
# then skips passes a compiler cleanly.
#
# Usage: verify-stack.sh [phase ...]
#   phases: rpc-surface | e2e-go | conformance | dev-bootstrap | sdk | dast
#   (default: all of them, in that order)
#
# A subset still boots the stack, runs the preflight and asserts readiness. It
# exists so `task backend:test:rpc-surface` can be one phase of this script
# rather than a second, unguarded copy of the same boot sequence — the copy it
# replaced had neither the collision check nor the image rebuild, so it quietly
# tested whatever image happened to be lying around.
#
# Requires: docker, go, jq, yq, curl, nuclei. ~5 minutes after the image build.

set -euo pipefail

ALL_PHASES=(rpc-surface e2e-go conformance dev-bootstrap sdk dast)

requested=("$@")
[[ ${#requested[@]} -eq 0 ]] && requested=("${ALL_PHASES[@]}")
for want in "${requested[@]}"; do
    case " ${ALL_PHASES[*]} " in
    *" $want "*) ;;
    *)
        echo "unknown phase: $want (want one of: ${ALL_PHASES[*]})" >&2
        exit 2
        ;;
    esac
done
selected() { [[ " ${requested[*]} " == *" $1 "* ]]; }

root=$(git rev-parse --show-toplevel)
cd "$root"

project=${PALADIN_VERIFY_PROJECT:-paladin-verify-deep}
compose=(docker compose -p "$project" -f frontend/tests/e2e/docker-compose.test.yaml)

# Host ports and the collision check live in scripts/stack-ports.sh, shared with
# the Playwright gate (frontend/scripts/verify-e2e.sh) because both boot the same
# compose file. Override them together to run this beside that one:
#
#   PALADIN_VERIFY_PROJECT=paladin-alt PALADIN_E2E_PORT_UI=13000 \
#   PALADIN_E2E_PORT_DATA=18080 PALADIN_E2E_PORT_IAM=18085 \
#   PALADIN_E2E_PORT_ADMIN=18090 PALADIN_E2E_PORT_S3=19000 \
#   PALADIN_E2E_PORT_PG=15434  task backend:test:stack
# shellcheck source=SCRIPTDIR/../../scripts/stack-ports.sh
source "$root/scripts/stack-ports.sh"
# mint_session <audience> <subject> <claims> — a dev session, signed ES256 by
# the key compose generated under the kid the iam role's JWKS names, as the
# minting role signs one (ADR-0047). Through the backend's own Taskfile, for
# the reason given at phase_dev_bootstrap.
mint_session() {
    task -s -t "$root/backend/Taskfile.yaml" auth:mint-token \
        JWT_ALG=ES256 JWT_SECRET="$(cat "$PALADIN_SESSION_KEY_FILE")" STEP_FLAGS="--kid $PALADIN_SESSION_KID" \
        JWT_ISS="$PALADIN_JWT_ISSUER" JWT_AUD="$1" JWT_SUB="$2" JWT_CLAIMS="$3"
}

# ─── phases ──────────────────────────────────────────────────────────────────

# The only check that covers all RPC declarations at once, enumerated from the
# protobuf descriptors rather than a list someone maintains. PALADIN_RPC_SURFACE=1
# turns its t.Skip into a failure: an unreachable stack must fail the gate, not
# be excused by it.
phase_rpc_surface() {
    echo ">>> [stack] RPC surface"
    cd backend
    PALADIN_RPC_SURFACE=1 go test -tags=integration -count=1 \
        -timeout=10m -run 'Surface|RPC' ./tests/integration/...
}

# The suite skips itself when PALADIN_E2E_ADMIN_URL is unset, and a skipped suite
# prints `ok` — indistinguishable from a passing one at the exit code. The var
# is exported below so the skip cannot fire; these assertions are what prove it
# didn't, because "the gate ran and asserted nothing" is the exact state this
# whole script exists to make impossible.
phase_e2e_go() {
    echo ">>> [stack] Go admin e2e"
    local log
    log=$(mktemp "${TMPDIR:-/tmp}/paladin-e2e-go.XXXXXX")
    (cd backend && go test -tags=e2e -count=1 -timeout=10m -v ./tests/e2e/...) | tee "$log"
    if grep -q -- '--- SKIP' "$log"; then
        echo "!!! the admin e2e suite SKIPPED — a skip here is a silent pass" >&2
        grep -- '--- SKIP' "$log" >&2
        return 1
    fi
    if ! grep -q -- '--- PASS' "$log"; then
        echo "!!! the admin e2e suite ran no tests" >&2
        return 1
    fi
    rm -f "$log"
}

# The conformance suite states what a storage backend must do for Paladin to
# work, and it had the same problem as everything else here: it skips without
# an endpoint, `tagged:compile` says so in as many words ("it never runs in the
# gate — which is exactly the condition under which the other two rotted"), and
# nothing supplied one. The stack already publishes MinIO on :9000 under its
# root credentials, so an endpoint costs nothing and the suite creates and
# removes its own bucket.
#
# This is MinIO conformance, not S3 conformance — the point is to notice when
# an assertion stops holding anywhere, not to certify AWS. The real-AWS profile
# is in tests/conformance/README.md and stays a deliberate, credentialed run.
phase_conformance() {
    echo ">>> [stack] S3 conformance (MinIO)"
    local log
    log=$(mktemp "${TMPDIR:-/tmp}/paladin-conformance.XXXXXX")
    (cd backend && PALADIN_CONFORMANCE_ENDPOINT="$stack_s3_url" \
        PALADIN_CONFORMANCE_PROVIDER=minio \
        PALADIN_CONFORMANCE_ACCESS_KEY=paladin-e2e-access \
        PALADIN_CONFORMANCE_SECRET_KEY=paladin-e2e-secret-key \
        PALADIN_CONFORMANCE_PATH_STYLE=true \
        go test -tags=conformance -count=1 -timeout=10m -v ./tests/conformance/...) | tee "$log"
    # Same reason as the readiness step: the suite's whole failure mode is
    # skipping quietly, so "it passed" has to mean "it asserted".
    if ! grep -q -- '--- PASS' "$log"; then
        echo "!!! the conformance suite asserted nothing" >&2
        return 1
    fi
    rm -f "$log"
}

# Run TWICE, and both runs must pass. Once proves it works against an empty
# database; twice proves the idempotency keys do what the script claims — every
# Create* here is rejected outright without an Idempotency-Key, and the keys are
# derived from resource identity so a second run replays rather than colliding.
# A single run cannot tell a replay from `ensure` quietly forgiving an
# already_exists.
phase_dev_bootstrap() {
    echo ">>> [stack] dev-bootstrap.sh (twice — the second run proves idempotency)"
    # The token must be BOUND to the tenant the script provisions, not merely
    # platform-admin. A platform-only token (no `tenant` claim) gets through
    # CreateTenant and CreateBucket — both cross-tenant admin writes — and then
    # fails on CreateCollection with "principal is not bound to a tenant",
    # because a collection is created by a member of the tenant that owns it.
    # That is the shape of the dev token the script documents; minting a rootier
    # one is not a stronger test, just a differently broken one.
    #
    # The tenant does not exist at mint time and does not need to: the claim is
    # read from the token, and step 1 of the script is what creates the row.
    local dev_tenant=3a823fd4-0b3d-4ce2-a280-93b8d75cc07b
    #
    # Minted by the shared auth task: the bash minter this called was removed
    # with the move to it, and this phase failed on the missing file from then.
    # The variables go on the command line because an include's own vars do not
    # override ones the task declares, and command-line vars do. Through the
    # backend's own Taskfile: an entry point runs it as a child process and
    # hands on only a few variables, so these would fall back to defaults.
    local claims
    claims=$(jq -nc --arg t "$dev_tenant" \
        '{roles: ["platform.admin"], tenant: $t, tenant_slug: "ui-dev"}')
    JWT=$(mint_session paladin-admin verify-deep "$claims")
    export JWT
    export TENANT_ID="$dev_tenant"
    # BUCKET_ID matches the bucket compose actually created in MinIO
    # (PALADIN_STORAGE_BACKENDS_PRIMARY_BUCKET), not the script's cluster-shaped
    # default — otherwise it registers a bucket row for a bucket that is not
    # there.
    export PALADIN_HOST="$stack_data_url"
    export PALADIN_ADMIN_HOST="$stack_admin_url"
    export BUCKET_ID=paladin-e2e
    bash frontend/scripts/dev-bootstrap.sh
    bash frontend/scripts/dev-bootstrap.sh
}

# The SDK scenarios (sdk/testdata/scenarios.json), driven by both SDKs against
# the stack: the Go and Python runners must agree with the server, not just
# with their own fakes. Runs dev-bootstrap first — idempotent, as its phase
# proves — for the tenant and collection the scenarios write to, with a
# data-plane token bound to that tenant.
phase_sdk() {
    echo ">>> [stack] SDK conformance (Go and Python)"
    local dev_tenant=3a823fd4-0b3d-4ce2-a280-93b8d75cc07b claims log
    # The bucket seaweedfs-setup creates beside the first
    # (frontend/tests/e2e/docker-compose.test.yaml).
    local sdk_versioned_bucket=paladin-e2e-versioned sdk_versioned_collection=versioned
    claims=$(jq -nc --arg t "$dev_tenant" \
        '{roles: ["platform.admin"], tenant: $t, tenant_slug: "ui-dev"}')
    JWT=$(mint_session paladin-admin verify-deep "$claims")
    TENANT_ID="$dev_tenant" PALADIN_HOST="$stack_data_url" PALADIN_ADMIN_HOST="$stack_admin_url" \
        BUCKET_ID=paladin-e2e JWT="$JWT" bash frontend/scripts/dev-bootstrap.sh >/dev/null
    # A second collection, on the stack's second bucket with versioning on,
    # for the scenarios that keep versions.
    TENANT_ID="$dev_tenant" PALADIN_HOST="$stack_data_url" PALADIN_ADMIN_HOST="$stack_admin_url" \
        BUCKET_ID="$sdk_versioned_bucket" COLLECTION="$sdk_versioned_collection" \
        BUCKET_VERSIONING=true JWT="$JWT" \
        bash frontend/scripts/dev-bootstrap.sh >/dev/null
    PALADIN_SDK_TOKEN=$(mint_session paladin-data verify-deep-sdk "$claims")
    export PALADIN_SDK_TOKEN
    export PALADIN_SDK_DATA_URL="$stack_data_url"
    export PALADIN_SDK_COLLECTION="tenants/$dev_tenant/collections/default"
    export PALADIN_SDK_VERSIONED_COLLECTION="tenants/$dev_tenant/collections/$sdk_versioned_collection"
    log=$(mktemp "${TMPDIR:-/tmp}/paladin-sdk.XXXXXX")
    (cd sdk/go && go test -tags=sdkconformance -count=1 -timeout=10m -v ./conformance/...) | tee "$log"
    if grep -q -- '--- SKIP' "$log" || ! grep -q -- '--- PASS: TestScenarios' "$log"; then
        echo "!!! the Go SDK scenarios did not all run and pass" >&2
        return 1
    fi
    (cd sdk/python && PALADIN_SDK_CONFORMANCE=1 uv run --quiet pytest -q -rs tests/conformance) | tee "$log"
    if grep -qi 'skipped' "$log" || ! grep -qE '[0-9]+ passed' "$log"; then
        echo "!!! the Python SDK scenarios did not all run and pass" >&2
        return 1
    fi
    rm -f "$log"
}

# ─── the stack ───────────────────────────────────────────────────────────────

# The nuclei scan of every plane (backend/tests/api/security/nuclei): first
# the templates against a server with each flaw they look for, since a template
# that never matches passes too, then the planes, the MCP server and ingest
# among them, with Paladin's templates and the pinned community ones. Any
# finding fails. The console's origin is scanned by the e2e gate, which has
# the console image.
phase_dast() {
    echo ">>> [stack] nuclei DAST (data / iam / admin / mcp / ingest)"
    # --no-deps: what mcp and ingest depend on (api, the one-shot bootstrap)
    # has run, and bringing the chain up again re-runs the one-shot
    # seaweedfs-setup, which then fails.
    "${compose[@]}" up --wait --no-deps mcp ingest
    backend/tests/api/security/nuclei/selfcheck.sh
    local claims token share community
    claims=$(jq -nc --arg t 3a823fd4-0b3d-4ce2-a280-93b8d75cc07b \
        '{roles: ["platform.admin"], tenant: $t, tenant_slug: "ui-dev"}')
    token=$(mint_session paladin-admin verify-deep-dast "$claims")
    # credential-echo reads ListBackends with this token: one the plane
    # refused would leave the template nothing to read, and pass.
    curl -fsS -o /dev/null -H "Authorization: Bearer $token" -H 'Content-Type: application/json' \
        -H 'Connect-Protocol-Version: 1' -d '{}' \
        "$stack_admin_url/paladin.admin.v1.BackendService/ListBackends" || {
        echo "!!! the admin plane refused the dast phase's token" >&2
        return 1
    }
    share=$(yq '.share.public_url' backend/configs/compose.yaml)
    share=${share#*://}
    community=$(scripts/nuclei-templates.sh "${PALADIN_NUCLEI_TEMPLATES_DIR:-${TMPDIR:-/tmp}/paladin-nuclei-templates}")
    NUCLEI_TARGETS="$stack_data_url $stack_iam_url $stack_admin_url ${stack_mcp_url%/mcp} $stack_ingest_url" \
        NUCLEI_SHARE_HOST="$share" NUCLEI_ADMIN_TOKEN="$token" NUCLEI_COMMUNITY_TEMPLATES="$community" \
        backend/tests/api/security/run-nuclei.sh
}

session_dir=$(mktemp -d "${TMPDIR:-/tmp}/verify-stack-session.XXXXXX")
cleanup() {
    "${compose[@]}" down -v >/dev/null 2>&1 || true
    rm -rf "$session_dir"
}
trap cleanup EXIT
"${compose[@]}" down -v >/dev/null 2>&1 || true

require_free_ports "task backend:test:stack" || exit 1

# `api iam admin` rather than the whole file. The console image is the Playwright
# suite's dependency; none of these gates opens a browser, and requiring a
# frontend build to run backend gates is how a gate acquires a reason to be
# skipped. compose still pulls in postgres, migrate, promote-app-role,
# bootstrap and minio as declared dependencies.
stack_pull_thirdparty frontend/tests/e2e/docker-compose.test.yaml
stack_use_built_image "$STACK_CORE_TAG_VAR" "$STACK_CORE_INFO" "${PALADIN_IMAGE_PREFIX}/${STACK_CORE_IMAGE}" || exit 1

echo ">>> [stack] booting api + iam + admin (${STACK_CORE_IMAGE}:${PALADIN_CORE_TAG})"
"${compose[@]}" up --wait api iam admin

# Matches backend/configs/compose.yaml (auth.issuer).
export PALADIN_JWT_ISSUER=paladin-dev
stack_export_urls

# The session key compose generated into the iam container's volume, read
# through the one-shot container that wrote it, and its kid from the JWKS the
# iam role serves: the dev tokens below are signed as the server signs them.
export PALADIN_SESSION_KEY_FILE="$session_dir/session-key.pem"
"${compose[@]}" run --rm --no-deps --entrypoint cat capability-key /session/session-key.pem >"$PALADIN_SESSION_KEY_FILE"
PALADIN_SESSION_KID=$(curl -fsS "$stack_iam_url/.well-known/jwks.json" | jq -r '.keys[0].kid')
export PALADIN_SESSION_KID

# Readiness, asserted rather than assumed — and the one place TestSmokeStackReady
# runs at all.
#
# It belongs to the boot, not to a phase: it is the claim every phase below
# depends on ("all three planes answer /readyz"), so a subset run gets it too,
# and a failure here names the plane instead of surfacing as a mystery inside
# whichever suite happened to go first.
#
# PALADIN_SMOKE=1 is what makes it a test. Without it the test probes the data
# plane,
# finds nothing and skips — correct for a bare `go test -tags=integration`,
# which is why it is written that way. But the phase below filters on
# `-run 'Surface|RPC'`, which does not match `TestSmokeStackReady`, so between
# the two halves of verify-deep this test executed nowhere: it skipped in the
# stackless half and was filtered out of the half that had a stack. A test that
# runs in neither is exactly what this script was built to make impossible, and
# it was one of its own blind spots.
#
# The PASS assertion is not belt-and-braces: `-run` that matches nothing prints
# a warning and exits 0, so a rename would turn this step back into the silence
# it was written to end.
echo ">>> [stack] readiness (data / iam / admin)"
smoke_log=$(mktemp "${TMPDIR:-/tmp}/paladin-smoke.XXXXXX")
(cd backend && PALADIN_SMOKE=1 go test -tags=integration -count=1 \
    -timeout=2m -v -run TestSmokeStackReady ./tests/integration/...) | tee "$smoke_log"
if ! grep -q -- '--- PASS: TestSmokeStackReady' "$smoke_log"; then
    echo "!!! TestSmokeStackReady did not run — has it been renamed?" >&2
    exit 1
fi
rm -f "$smoke_log"

# Iterate ALL_PHASES, not the request, so the order is the script's and not the
# caller's argument order. Each phase runs in a subshell: phase_rpc_surface cd's
# into backend/ and the next phase must not inherit that.
for phase in "${ALL_PHASES[@]}"; do
    selected "$phase" || continue
    ("phase_${phase//-/_}")
done

echo ">>> [stack] passed: ${requested[*]}"
