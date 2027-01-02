#!/bin/sh
# Stub stand-in for agmsg's own scripts/api.sh, used only by panemux's e2e
# harness. agmsg (github.com/fujibee/agmsg) is a separate, operator-installed
# tool outside this repository (see docs/security/relay.md), so the suite must
# not depend on a machine's real installation. This stub
# implements just the messages read call panemux's local relay transport makes:
#
#   api.sh get teams <team> messages --limit <n>
#
# It prints the JSONL message store send.sh appends to. Everything below the
# script boundary — exec, argv construction, JSONL parsing, Publisher cursor
# filtering, and delivery — is the real implementation, not a stub.
#
# The verb arguments are deliberately ignored: the store is seeded and
# written only by this harness. --limit is not ignored, because relay
# regression tests use it to distinguish cold-start backfills from steady-state
# windows; like agmsg's real messages verb, it returns the newest matching rows.
set -eu

limit=
while [ "$#" -gt 0 ]; do
    if [ "$1" = --limit ]; then
        shift
        limit="${1:-}"
    fi
    shift || true
done
case $limit in
    "") ;;
    *[!0-9]*|0*) exit 2 ;;
esac

STORE="$(dirname "$0")/../messages.jsonl"
[ -f "$STORE" ] || exit 0
if [ -n "$limit" ]; then
    tail -n "$limit" "$STORE"
else
    cat "$STORE"
fi
