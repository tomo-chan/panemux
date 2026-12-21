#!/bin/sh
# Boots a real panemux binary for the Playwright suite.
#
#   run-panemux-e2e.sh [fixture-config-name] [port] [build-tags]
#
# Every argument is optional. The first two default to the original
# single-server harness (workspace-switch.yml on :4173), so
# playwright.config.ts's other webServer entries only have to name what
# differs. build-tags, when given, are passed to `go run -tags`: the
# task-dashboard fixture names panemux_fixture_agent, which registers the
# fixture agent (issue #377). E2E_STAND_INS, a fixture's colon-separated
# directories of stand-ins for real CLIs, is put first on PATH right before
# `go run`: the runtime selection above puts the SDK's bin ahead of
# everything, and panemux must find the stand-ins, never a real CLI there. The fixture config is
# copied out of the repository into a temp directory first: panemux rewrites
# its own config file on some API calls, and a tracked fixture must never be
# mutated by a test run.
#
# PANEMUX_E2E_BIN_DIR, when set, names a directory build-e2e-binaries.sh built
# both binaries into, after the frontend: each server then starts its binary.
# Playwright starts its webServer entries one after another, so building in
# each of them costs a frontend build and a `go run` per entry. CI sets it, so
# the unset path (the build lock and `go run`) runs only locally, where
# make test-e2e takes it; running one CI server through it would cost the
# build and `go run` back. Set it only in CI: locally it starts whatever
# binaries and dist were last built, without checking they are current.
set -eu

# Pin direct execution and every Go subprocess to this checkout's go.mod.
panemux_toolchain_root=$(CDPATH='' cd -- "$(dirname -- "$0")/../.." && pwd)
panemux_runtime_scripts="$panemux_toolchain_root/scripts"
. "$panemux_runtime_scripts/runtime-env.sh"
panemux_runtime "$panemux_toolchain_root" || exit 1

cd "$(dirname "$0")/../.."

E2E_CONFIG_NAME="${1:-workspace-switch.yml}"
E2E_PORT="${2:-4173}"
E2E_TAGS="${3:-}"

export GOCACHE="${TMPDIR:-/tmp}/panemux-playwright-gocache"
mkdir -p "$GOCACHE"
E2E_CONFIG_DIR="${TMPDIR:-/tmp}/panemux-playwright-config"
mkdir -p "$E2E_CONFIG_DIR"
E2E_CONFIG_PATH="$E2E_CONFIG_DIR/$E2E_CONFIG_NAME"
cp "frontend/e2e/$E2E_CONFIG_NAME" "$E2E_CONFIG_PATH"

# Every webServer entry runs this script concurrently, and they would
# otherwise all build into the same frontend/dist directory at once — which
# `go run` then embeds, possibly mid-write. mkdir is atomic on every POSIX
# filesystem, so it is the portable lock primitive here (flock is not
# available everywhere this suite runs).
if [ -z "${PANEMUX_E2E_BIN_DIR:-}" ]; then
    E2E_BUILD_LOCK="${TMPDIR:-/tmp}/panemux-playwright-build.lock"
    while ! mkdir "$E2E_BUILD_LOCK" 2>/dev/null; do
        sleep 1
    done
    trap 'rmdir "$E2E_BUILD_LOCK" 2>/dev/null || true' EXIT INT TERM
    make build-frontend >/dev/null
    rmdir "$E2E_BUILD_LOCK"
    trap - EXIT INT TERM
fi

. frontend/e2e/stand-ins.sh
e2e_stand_ins_first "${E2E_STAND_INS:-}" || exit 1
if [ -n "${PANEMUX_E2E_BIN_DIR:-}" ]; then
    exec "$PANEMUX_E2E_BIN_DIR/panemux${E2E_TAGS:+-$E2E_TAGS}" --config "$E2E_CONFIG_PATH" --port "$E2E_PORT"
fi
exec go run ${E2E_TAGS:+-tags "$E2E_TAGS"} ./cmd/panemux --config "$E2E_CONFIG_PATH" --port "$E2E_PORT"
