#!/bin/sh
# Runs the repository's two golangci-lint passes over the given packages:
# first the full lint with the fixture-agent build tag, then depguard without
# it. The tag and untagged builds select disjoint files, so the architecture
# boundary needs both selections.
#
# Usage: scripts/golangci_lint.sh <golangci-lint> <cache-root> <fixture-tag> <package>...
#
# GOFLAGS is set explicitly for both invocations: an empty process GOFLAGS
# would still let Go's persistent GOENV file supply tags, while these non-empty
# values control the very build selections these passes are meant to make.
# Both selections share the checkout-local cache root. golangci-lint v2.16.0
# distinguishes entries for the files each build selection compiles or
# ignores, so a result for one selection is not reused for the other.

set -u

if [ "$#" -lt 4 ]; then
	echo "usage: $0 <golangci-lint> <cache-root> <fixture-tag> <package>..." >&2
	exit 2
fi

lint=$1
cache_root=$2
fixture_tag=$3
shift 3

if ! mkdir -p "$cache_root"; then
	echo "golangci_lint.sh: cannot create lint cache under $cache_root" >&2
	exit 1
fi

status=0
if ! GOFLAGS="-tags=$fixture_tag" GOLANGCI_LINT_CACHE="$cache_root" \
	"$lint" run --build-tags "$fixture_tag" "$@"; then
	status=1
fi
if ! GOFLAGS='-tags=' GOLANGCI_LINT_CACHE="$cache_root" \
	"$lint" run --enable-only depguard "$@"; then
	status=1
fi
exit "$status"
