#!/bin/sh
# Runs the repository's two golangci-lint passes over the given packages:
# first the full lint with the fixture-agent build tag, then depguard without
# it. The tag and untagged builds select disjoint files, so the architecture
# boundary needs both selections.
#
# Usage: scripts/golangci_lint.sh <golangci-lint> <cache-root> <fixture-tag> <package>...
#
# GOFLAGS is emptied for both invocations: an inherited -tags would otherwise
# change the very build selection these passes are meant to control. The two
# selections also use separate directories beneath the checkout-local cache
# root, so a result for one selection is never reused for the other.

set -u

if [ "$#" -lt 4 ]; then
	echo "usage: $0 <golangci-lint> <cache-root> <fixture-tag> <package>..." >&2
	exit 2
fi

lint=$1
cache_root=$2
fixture_tag=$3
shift 3

tagged_cache="$cache_root/with-$fixture_tag"
untagged_cache="$cache_root/without-$fixture_tag"
if ! mkdir -p "$tagged_cache" "$untagged_cache"; then
	echo "golangci_lint.sh: cannot create lint cache under $cache_root" >&2
	exit 1
fi

status=0
if ! GOFLAGS= GOLANGCI_LINT_CACHE="$tagged_cache" \
	"$lint" run --build-tags "$fixture_tag" "$@"; then
	status=1
fi
if ! GOFLAGS= GOLANGCI_LINT_CACHE="$untagged_cache" \
	"$lint" run --enable-only depguard "$@"; then
	status=1
fi
exit "$status"
