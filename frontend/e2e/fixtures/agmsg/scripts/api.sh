#!/bin/sh
# Stub stand-in for agmsg's own scripts/api.sh, used only by panemux's e2e
# harness. agmsg (github.com/fujibee/agmsg) is a separate, operator-installed
# tool that panemux never installs itself (see docs/security/agent-board.md), so a
# machine running this suite has no real installation to read from. This stub
# implements the read calls panemux's relay makes:
#
#   api.sh get teams <team> members
#   api.sh get teams <team> messages --limit <n> [--before-id <id>]
#
# It prints the JSONL message store send.sh appends to. Everything below the
# script boundary — exec, argv construction, JSONL parsing, cursor filtering,
# and the relay — is the real implementation, not a stub.
#
# The team argument is deliberately ignored: the store is seeded and written
# only by this harness. --limit is not ignored, because relay regression tests
# use it to distinguish page sizes; like agmsg's real messages verb, this
# returns the newest matching rows before the optional opaque id.
set -eu

verb="${4:-}"
limit=
before_id=
while [ "$#" -gt 0 ]; do
    if [ "$1" = --limit ]; then
        shift
        limit="${1:-}"
    elif [ "$1" = --before-id ]; then
        shift
        before_id="${1:-}"
    fi
    shift || true
done
case $limit in
    "") ;;
    *[!0-9]*|0*) exit 2 ;;
esac

ROOT="$(dirname "$0")/.."
if [ "$verb" = members ]; then
    [ -f "$ROOT/members.jsonl" ] || exit 0
    cat "$ROOT/members.jsonl"
    exit 0
fi

STORE="$ROOT/messages.jsonl"
[ -f "$STORE" ] || exit 0
awk -v id="$before_id" -v limit="$limit" '
{
    rows[NR] = $0
    if (id != "" && index($0, "\"id\":\"" id "\"") != 0) {
        end = NR - 1
        found = 1
    }
}
END {
    if (id != "" && !found) {
        exit 0
    }
    if (id == "") {
        end = NR
    }
    start = 1
    if (limit != "" && end - limit + 1 > start) {
        start = end - limit + 1
    }
    for (i = start; i <= end; i++) {
        print rows[i]
    }
}
' "$STORE"
