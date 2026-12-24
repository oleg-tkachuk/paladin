#!/usr/bin/env bash
# py-sdk-compat.sh — install the Python SDK's wheel into a fresh environment
# beside the given requirements, and run its tests there.
#
#   scripts/py-sdk-compat.sh [--without-extras] <python> [requirement...]
#   scripts/py-sdk-compat.sh 3.13 protobuf==6.33.5
#   scripts/py-sdk-compat.sh 3.14 hatchet-sdk==1.41.1
#   scripts/py-sdk-compat.sh --matrix     every cell of sdk/python/compat.json
#   scripts/py-sdk-compat.sh --list       those cells, one per line
#
# The wheel is installed with its tls extra, and biscuit-python beside it, which
# the TLS and attenuation tests need, unless --without-extras: that cell checks
# the SDK imports and works without them.
#
# The SDK's own lock resolves one protobuf; a consumer's environment resolves
# another, from the SDK's declared ranges and its own pins. This is that
# environment: the built wheel, not the source tree, so a range that admits a
# runtime the stubs refuse fails here rather than at a consumer's import.
#
# --matrix builds the wheel and reads the test dependencies once, installs
# every Python the cells need in one go, then runs the cells side by side,
# PY_SDK_COMPAT_JOBS at a time (default: one per CPU). It says what it is doing
# as it goes, and a line per cell as each ends: its result, how long it took
# and pytest's summary. A failed cell's output is printed whole at the end;
# under GitHub Actions every cell's is, folded into a group.

set -euo pipefail

root=$(git rev-parse --show-toplevel)
readonly SDK="$root/sdk/python"
# The cells CI runs; one list, so a local run checks the same ones.
readonly MATRIX="$SDK/compat.json"
# The package's own name, for installing the wheel with an extra.
readonly PACKAGE=paladin-sdk
readonly TLS_EXTRA=tls
# What the tests themselves import, at the versions the SDK's lock holds.
# Not the whole dev group: its generator pins protobuf, and its optional
# google-crc32c would hide the path where that extra is absent.
readonly TEST_DEPS='^(pytest|cryptography|biscuit-python|protovalidate|protobuf-py|protobuf-py-ext)=='
# The biscuit extra's package, which a cell without the extras leaves out.
readonly BISCUIT_DEP='^biscuit-python=='

usage() {
    echo "usage: $0 [--without-extras] <python> [requirement...] | $0 --matrix | $0 --list" >&2
    exit 2
}

# cells prints every cell as "python<TAB>requirement<TAB>extras", extras being
# true or false: each python × with pair with the extra, then each include entry
# as a cell of its own.
cells() {
    jq -r '(.python[] as $p | .with[] as $w | [$p, $w, true]), (.include[] | [.python, .with, .without_extras != true]) | @tsv' "$MATRIX"
}

# build_wheel builds the SDK's wheel into $1 and prints its path.
build_wheel() {
    uv build --quiet --wheel --out-dir "$1" "$SDK"
    find "$1" -name '*.whl' | head -1
}

# test_deps prints the test requirements, one per line.
test_deps() {
    (cd "$SDK" && uv export --quiet --frozen --only-group dev --no-hashes --no-annotate --no-emit-project) |
        grep -E "$TEST_DEPS"
}

# run_cell <wheel> <deps file> <extras> <python> [requirement...] installs the
# wheel and the test requirements into a fresh venv and runs the tests.
run_cell() {
    local wheel=$1 deps_file=$2 with_extras=$3 python=$4
    shift 4
    local venv
    venv=$(mktemp -d)
    # shellcheck disable=SC2064 # expand now: the variable is local
    trap "rm -rf '$venv'" RETURN

    local -a deps
    mapfile -t deps <"$deps_file"
    local sdk_requirement=$wheel
    if [[ $with_extras == true ]]; then
        sdk_requirement="${PACKAGE}[${TLS_EXTRA}] @ file://${wheel}"
    else
        mapfile -t deps < <(grep -vE "$BISCUIT_DEP" "$deps_file")
    fi
    # Each step stops the cell itself: --matrix runs it as an `if` condition,
    # where set -e does not, and a failed install would run on into an import
    # error that hides why.
    uv venv --quiet --python "$python" "$venv" || return
    uv pip install --quiet --python "$venv" "$sdk_requirement" "${deps[@]}" "$@" || return

    # From outside the source tree: the tests import the installed wheel.
    (
        cd "$SDK/tests"
        "$venv/bin/python" -c '
import sys, google.protobuf, connectrpc, paladin
assert "site-packages" in paladin.__file__, paladin.__file__
import importlib.util
for module in ("httpcore", "biscuit_auth"):
    has = importlib.util.find_spec(module) is not None
    assert has == (sys.argv[1] == "true"), f"{module} installed: {has}, wanted: {sys.argv[1]}"
print(f"python {sys.version.split()[0]} protobuf {google.protobuf.__version__} extras {sys.argv[1]} paladin {paladin.__file__}")' "$with_extras" || exit
        "$venv/bin/python" -m pytest --quiet --rootdir "$SDK" -p no:cacheprovider .
    )
}

# PREFIX starts every line the matrix prints about its progress.
readonly PREFIX=">>> [py-sdk-compat]"
# PYTEST_SUMMARY matches pytest's closing line, "552 passed, 9 skipped in 2.1s",
# whose counts the cell's line repeats.
readonly PYTEST_SUMMARY='[0-9]+ (passed|failed|error)'
# ERROR_LINE matches the line uv or Python names a failure with.
readonly ERROR_LINE='^(error|[A-Za-z]*Error):'
readonly SECONDS_PER_MINUTE=60

# say prints one line of progress.
say() {
    echo "$PREFIX $*"
}

# elapsed prints $1 seconds as "1m05s", or "42s" under a minute.
elapsed() {
    local s=$1
    if ((s >= SECONDS_PER_MINUTE)); then
        printf '%dm%02ds' $((s / SECONDS_PER_MINUTE)) $((s % SECONDS_PER_MINUTE))
    else
        printf '%ds' "$s"
    fi
}

# summary_of prints the pytest summary in log $1, or, when the cell ended
# before pytest did, its first error line, else its last line.
summary_of() {
    local line
    line=$(grep -E "$PYTEST_SUMMARY" "$1" | tail -1 || true)
    if [[ -n $line ]]; then
        # pytest wraps it in "=" rules and ends it with its own time; the
        # counts are what matter, and the cell's line has the time.
        line=${line//=/}
        line=${line%% in [0-9]*}
    else
        line=$(grep -m1 -E "$ERROR_LINE" "$1" || tail -1 "$1")
    fi
    # Without the indentation it carried.
    echo "${line#"${line%%[![:space:]]*}"}"
}

cpus() {
    getconf _NPROCESSORS_ONLN 2>/dev/null || echo 1
}

# label names a cell the way CI names it.
label() {
    local text="python $1, $2"
    [[ $3 == true ]] || text+=", no extras"
    echo "$text"
}

run_matrix() {
    local work
    work=$(mktemp -d)
    # shellcheck disable=SC2064 # expand now: the variable is local
    trap "rm -rf '$work'" EXIT

    local started=$SECONDS
    say "building the wheel"
    local wheel
    wheel=$(build_wheel "$work/dist")
    test_deps >"$work/deps"

    local -a rows
    mapfile -t rows < <(cells)
    # Every interpreter first, in one call: cells that share one would
    # otherwise race to download it.
    local -a pythons
    mapfile -t pythons < <(printf '%s\n' "${rows[@]}" | cut -f1 | sort -u)
    say "installing Python ${pythons[*]}"
    uv python install --quiet "${pythons[@]}"

    local jobs=${PY_SDK_COMPAT_JOBS:-$(cpus)}
    say "running ${#rows[@]} cells, $jobs at a time"
    local i running=0
    for i in "${!rows[@]}"; do
        local python with extras
        IFS=$'\t' read -r python with extras <<<"${rows[$i]}"
        (
            local cell_started=$SECONDS status=ok mark="✔"
            if ! run_cell "$wheel" "$work/deps" "$extras" "$python" "$with" >"$work/$i.log" 2>&1 </dev/null; then
                status=failed mark="✘"
            fi
            echo "$status" >"$work/$i.status"
            # One line, printed whole, so the cells running beside it do not
            # interleave with it.
            printf '  %s %s (%s): %s\n' "$mark" "$(label "$python" "$with" "$extras")" \
                "$(elapsed $((SECONDS - cell_started)))" "$(summary_of "$work/$i.log")"
        ) &
        running=$((running + 1))
        if ((running >= jobs)); then
            wait -n || true
            running=$((running - 1))
        fi
    done
    wait

    local -a failed=()
    for i in "${!rows[@]}"; do
        local python with extras name status
        IFS=$'\t' read -r python with extras <<<"${rows[$i]}"
        name=$(label "$python" "$with" "$extras")
        status=$(cat "$work/$i.status" 2>/dev/null || echo failed)
        if [[ ${GITHUB_ACTIONS:-} == true ]]; then
            echo "::group::$name — $status"
            cat "$work/$i.log"
            echo "::endgroup::"
        elif [[ $status != ok ]]; then
            # Locally only a failed cell's output: a passing one said what
            # it had to in its line above.
            echo "=== $name — $status"
            cat "$work/$i.log"
        fi
        [[ $status == ok ]] || failed+=("$name")
    done

    local took
    took=$(elapsed $((SECONDS - started)))
    if ((${#failed[@]} > 0)); then
        echo "!!! ${#failed[@]} of ${#rows[@]} cells failed in $took:" >&2
        printf '      %s\n' "${failed[@]}" >&2
        exit 1
    fi
    echo "python sdk: all ${#rows[@]} cells passed in $took"
}

main() {
    (($# >= 1)) || usage
    case $1 in
    --list)
        cells
        exit 0
        ;;
    --matrix)
        run_matrix
        exit 0
        ;;
    esac

    with_extras=true
    if [[ $1 == --without-extras ]]; then
        with_extras=false
        shift
    fi
    (($# >= 1)) || usage
    python=$1
    shift

    work=$(mktemp -d)
    trap 'rm -rf "$work"' EXIT
    wheel=$(build_wheel "$work/dist")
    test_deps >"$work/deps"
    run_cell "$wheel" "$work/deps" "$with_extras" "$python" "$@"
}

# Sourced by its test for the helpers above; run, it runs.
if [[ ${BASH_SOURCE[0]} == "$0" ]]; then
    main "$@"
fi
