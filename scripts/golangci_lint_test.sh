#!/bin/sh
# Tests for scripts/golangci_lint.sh, the two golangci-lint passes used by
# make lint-go and pre-push.
#
# What it protects: the first pass must select the fixture-agent build, the
# second must run depguard without that tag, and neither may inherit exported
# or persistent GOFLAGS.
# Both passes share one cache because golangci-lint v2.16.0 distinguishes
# entries for the files each build selection compiles or ignores. A stand-in
# golangci-lint records exactly what the production wrapper passes, while a
# text check keeps the two production entry points wired to the wrapper.
#
# Run with: make test-golangci-lint

set -u

here=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd -P)
root=$(CDPATH='' cd -- "$here/.." && pwd -P)
script="$root/scripts/golangci_lint.sh"

work=$(mktemp -d "${TMPDIR:-/tmp}/panemux-golangci-lint-test.XXXXXX") || exit 1
trap 'rm -r "$work"' EXIT

failures=0
checks=0
fixture_tag=panemux_fixture_agent
packages=./internal/adapters/...

fail() {
	failures=$((failures + 1))
	echo "FAIL: $1"
	[ -n "${2:-}" ] && printf '%s\n' "$2" | sed 's/^/      /'
}
pass() { echo "ok   $1"; }

expect_file() { # name expected actual
	checks=$((checks + 1))
	if cmp -s "$2" "$3"; then
		pass "$1"
	else
		fail "$1" "$(diff -u "$2" "$3" 2>&1)"
	fi
}

expect_command_line() { # name file exact-command-line-without-indent
	checks=$((checks + 1))
	if sed 's/^[[:space:]]*//' "$2" | grep -Fx "$3" >/dev/null 2>&1; then
		pass "$1"
	else
		fail "$1" "missing exact line: $3"
	fi
}

mkdir -p "$work/bin"
cat > "$work/bin/golangci-lint" <<'SH'
#!/bin/sh
dir=${FAKE_GOLANGCI_RECORD_DIR:?}
count=0
if [ -f "$dir/count" ]; then
	count=$(cat "$dir/count")
fi
count=$((count + 1))
printf '%s\n' "$count" > "$dir/count"
{
	printf 'GOFLAGS=<%s>\n' "${GOFLAGS-unset}"
	printf 'GOLANGCI_LINT_CACHE=<%s>\n' "${GOLANGCI_LINT_CACHE-unset}"
	printf 'ARGS='
	for arg in "$@"; do
		printf '<%s>' "$arg"
	done
	printf '\n'
} > "$dir/$count"
exit "${FAKE_GOLANGCI_EXIT:-0}"
SH
chmod +x "$work/bin/golangci-lint"
fake="$work/bin/golangci-lint"
cache_root="$work/lint-cache"

run_helper() { # record-dir output
	mkdir -p "$1"
	FAKE_GOLANGCI_RECORD_DIR="$1" \
	GOFLAGS='-tags=panemux_fixture_agent' \
	GOLANGCI_LINT_CACHE="$work/inherited-cache" \
		sh "$script" "$fake" "$cache_root" "$fixture_tag" "$packages" > "$2" 2>&1
}

# A successful run invokes lint exactly twice, even when the caller exported
# hostile tag flags and an unrelated cache.
mkdir -p "$work/records-success"
run_helper "$work/records-success" "$work/success.out"
success_status=$?
checks=$((checks + 1))
if [ "$success_status" -eq 0 ] && [ -f "$work/records-success/1" ] &&
	[ -f "$work/records-success/2" ] && [ ! -e "$work/records-success/3" ]; then
	pass "the wrapper runs exactly two golangci-lint passes"
else
	fail "the wrapper runs exactly two golangci-lint passes" "$(cat "$work/success.out")"
fi

cat > "$work/expected-first" <<EXPECTED
GOFLAGS=<-tags=$fixture_tag>
GOLANGCI_LINT_CACHE=<$cache_root>
ARGS=<run><--build-tags><$fixture_tag><$packages>
EXPECTED
expect_file "the first pass controls tags, GOFLAGS, cache, and packages" \
	"$work/expected-first" "$work/records-success/1"

cat > "$work/expected-second" <<EXPECTED
GOFLAGS=<-tags=>
GOLANGCI_LINT_CACHE=<$cache_root>
ARGS=<run><--enable-only><depguard><$packages>
EXPECTED
expect_file "the second pass is the untagged depguard boundary" \
	"$work/expected-second" "$work/records-success/2"

checks=$((checks + 1))
if [ -d "$cache_root" ] && [ ! -e "$cache_root/with-$fixture_tag" ] &&
	[ ! -e "$cache_root/without-$fixture_tag" ]; then
	pass "both passes share the cache root without per-build directories"
else
	fail "both passes share the cache root without per-build directories"
fi

# A lint failure must not stop the second pass, and either failure must make
# the wrapper fail: reporting both passes matters more than stopping early.
mkdir -p "$work/records-failure"
FAKE_GOLANGCI_EXIT=1 run_helper "$work/records-failure" "$work/failure.out"
failure_status=$?
checks=$((checks + 1))
if [ "$failure_status" -ne 0 ] && [ -f "$work/records-failure/1" ] &&
	[ -f "$work/records-failure/2" ] && [ ! -e "$work/records-failure/3" ]; then
	pass "a lint failure still runs both passes and fails the wrapper"
else
	fail "a lint failure still runs both passes and fails the wrapper" \
		"status=$failure_status $(cat "$work/failure.out")"
fi

# The wrapper only protects the gate if the production entry points pass it the
# checkout-local cache, the fixture tag, and the intended packages.
expect_command_line "make lint-go derives the checkout-local cache" "$root/Makefile" \
	"cache=\"\$\$(sh '\$(CURDIR)/scripts/golangci_lint_cache.sh')\" && \\"
expect_command_line "make lint-go passes the cache, tag, and packages to the wrapper" "$root/Makefile" \
	"sh '\$(CURDIR)/scripts/golangci_lint.sh' '\$(GOLANGCI_LINT_BIN)' \"\$\$cache\" '\$(FIXTURE_AGENT_TAG)' ./..."
expect_command_line "pre-push derives the checkout-local cache" "$root/scripts/pre_push_check.sh" \
	"lint_cache=\$(sh \"\$toolchain_root/scripts/golangci_lint_cache.sh\") || return 1"
expect_command_line "pre-push passes the cache, tag, and packages to the wrapper" "$root/scripts/pre_push_check.sh" \
	"sh \"\$toolchain_root/scripts/golangci_lint.sh\" \"\$lint_bin\" \"\$lint_cache\" panemux_fixture_agent \"\$@\""

if [ "$failures" -ne 0 ]; then
	echo "golangci-lint wrapper tests: $failures of $checks failed"
	exit 1
fi
echo "golangci-lint wrapper tests: all $checks passed"
