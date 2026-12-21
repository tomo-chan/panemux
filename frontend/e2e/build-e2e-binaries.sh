#!/bin/sh
# Builds the two panemux binaries the E2E fixture servers run, into <dir>:
# panemux, and panemux-panemux_fixture_agent with the fixture agent's tag.
#
#   build-e2e-binaries.sh <dir>
#
# Build frontend/dist first (make build-frontend): the binaries embed it.
# Naming <dir> in PANEMUX_E2E_BIN_DIR then has run-panemux-e2e.sh start these
# binaries instead of building in every server Playwright starts (CI does).
set -eu

panemux_toolchain_root=$(CDPATH='' cd -- "$(dirname -- "$0")/../.." && pwd)
panemux_runtime_scripts="$panemux_toolchain_root/scripts"
. "$panemux_runtime_scripts/runtime-env.sh"
panemux_runtime "$panemux_toolchain_root" || exit 1

dir=${1:?usage: build-e2e-binaries.sh <dir>}
cd "$panemux_toolchain_root"
go build -o "$dir/panemux" ./cmd/panemux
# The name ends in the tag: run-panemux-e2e.sh starts panemux-<build-tags>.
go build -tags panemux_fixture_agent -o "$dir/panemux-panemux_fixture_agent" ./cmd/panemux
