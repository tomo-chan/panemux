#!/bin/sh
# Tests for scripts/octocov_ci.sh (staging, attempt-selection, sentinel, and
# workflow/config structural invariants).

set -u

root=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
script="$root/scripts/octocov_ci.sh"

work=$(mktemp -d "${TMPDIR:-/tmp}/panemux-octocov-ci-test.XXXXXX") || exit 1
trap 'rm -r "$work" 2>/dev/null || true' EXIT

failures=0
checks=0

pass() {
	checks=$((checks + 1))
	echo "ok   $1"
}

fail() {
	checks=$((checks + 1))
	failures=$((failures + 1))
	echo "FAIL $1" >&2
}

# 1. stage: gotest=success + coverage.out exists
case1="$work/case1"
mkdir -p "$case1/out"
printf 'mode: atomic\nexample.go:1.1,2.2 1 1\n' > "$case1/coverage.out"
if sh "$script" stage success "$case1/coverage.out" 1 "$case1/out" >/dev/null 2>&1 &&
	[ -f "$case1/out/attempt-1/coverage.out" ] &&
	[ ! -e "$case1/out/attempt-1/no-coverage" ] &&
	cmp -s "$case1/coverage.out" "$case1/out/attempt-1/coverage.out"; then
	pass "stage copies coverage.out when Test (Go) succeeded"
else
	fail "stage copies coverage.out when Test (Go) succeeded"
fi

# 2. stage: gotest=failure even when partial coverage.out exists -> sentinel only
case2="$work/case2"
mkdir -p "$case2/out"
printf 'mode: atomic\npartial.go:1.1,2.2 1 0\n' > "$case2/coverage.out"
if sh "$script" stage failure "$case2/coverage.out" 1 "$case2/out" >/dev/null 2>&1 &&
	[ -f "$case2/out/attempt-1/no-coverage" ] &&
	[ ! -e "$case2/out/attempt-1/coverage.out" ]; then
	pass "stage writes no-coverage sentinel and discards partial profile when Test (Go) failed"
else
	fail "stage writes no-coverage sentinel and discards partial profile when Test (Go) failed"
fi

# 3. stage: gotest=skipped + missing coverage.out -> sentinel
case3="$work/case3"
mkdir -p "$case3/out"
if sh "$script" stage skipped "$case3/missing.out" 2 "$case3/out" >/dev/null 2>&1 &&
	[ -f "$case3/out/attempt-2/no-coverage" ] &&
	[ ! -e "$case3/out/attempt-2/coverage.out" ]; then
	pass "stage writes no-coverage sentinel when Test (Go) was skipped"
else
	fail "stage writes no-coverage sentinel when Test (Go) was skipped"
fi

# 4. stage: invalid run attempts fail closed
bad_attempt_ok=1
for bad in abc 0 00 ""; do
	case4="$work/case4-$bad"
	mkdir -p "$case4/out"
	if sh "$script" stage success "$case1/coverage.out" "$bad" "$case4/out" >/dev/null 2>&1; then
		bad_attempt_ok=0
	fi
done
if [ "$bad_attempt_ok" -eq 1 ]; then
	pass "stage rejects non-positive or non-numeric run attempts"
else
	fail "stage rejects non-positive or non-numeric run attempts"
fi

# 5. select: single attempt-1/coverage.out (ci=success)
case5="$work/case5"
mkdir -p "$case5/inputs/attempt-1"
printf 'mode: set\na.go:1.1,1.2 1 1\n' > "$case5/inputs/attempt-1/coverage.out"
out5=$(sh "$script" select "$case5/inputs" success "$case5/dest.out" 2>/dev/null)
rc5=$?
if [ "$rc5" -eq 0 ] && [ "$out5" = "selected" ] &&
	cmp -s "$case5/inputs/attempt-1/coverage.out" "$case5/dest.out"; then
	pass "select picks single attempt-1 coverage.out when ci succeeded"
else
	fail "select picks single attempt-1 coverage.out when ci succeeded"
fi

# 6. select: numeric max across attempt-1, attempt-2, attempt-10
case6="$work/case6"
mkdir -p "$case6/inputs/attempt-1" "$case6/inputs/attempt-2" "$case6/inputs/attempt-10"
printf 'attempt-1\n' > "$case6/inputs/attempt-1/coverage.out"
printf 'attempt-2\n' > "$case6/inputs/attempt-2/coverage.out"
printf 'attempt-10\n' > "$case6/inputs/attempt-10/coverage.out"
out6=$(sh "$script" select "$case6/inputs" success "$case6/dest.out" 2>/dev/null)
rc6=$?
if [ "$rc6" -eq 0 ] && [ "$out6" = "selected" ] &&
	cmp -s "$case6/inputs/attempt-10/coverage.out" "$case6/dest.out"; then
	pass "select chooses attempt-10 over attempt-2 using numeric comparison"
else
	fail "select chooses attempt-10 over attempt-2 using numeric comparison"
fi

# 7. select: ignores non-numeric dirs, unrelated prefixes, and regular files
case7="$work/case7"
mkdir -p "$case7/inputs/attempt-3" "$case7/inputs/attempt-foo" "$case7/inputs/other-99"
printf 'not a dir\n' > "$case7/inputs/attempt-999"
printf 'attempt-3\n' > "$case7/inputs/attempt-3/coverage.out"
printf 'bad\n' > "$case7/inputs/attempt-foo/coverage.out"
printf 'bad\n' > "$case7/inputs/other-99/coverage.out"
out7=$(sh "$script" select "$case7/inputs" success "$case7/dest.out" 2>/dev/null)
rc7=$?
if [ "$rc7" -eq 0 ] && [ "$out7" = "selected" ] &&
	cmp -s "$case7/inputs/attempt-3/coverage.out" "$case7/dest.out"; then
	pass "select ignores non-numeric directories, unrelated prefixes, and files"
else
	fail "select ignores non-numeric directories, unrelated prefixes, and files"
fi

# 8. select: attempt-1/coverage.out + attempt-2/no-coverage (ci=failure) -> skipped
case8="$work/case8"
mkdir -p "$case8/inputs/attempt-1" "$case8/inputs/attempt-2"
printf 'stale-attempt-1\n' > "$case8/inputs/attempt-1/coverage.out"
: > "$case8/inputs/attempt-2/no-coverage"
out8=$(sh "$script" select "$case8/inputs" failure "$case8/dest.out" 2>/dev/null)
rc8=$?
if [ "$rc8" -eq 0 ] && [ "$out8" = "skipped" ] && [ ! -e "$case8/dest.out" ]; then
	pass "select refuses stale attempt-1 profile when latest attempt has no-coverage sentinel"
else
	fail "select refuses stale attempt-1 profile when latest attempt has no-coverage sentinel"
fi

# 9. select: attempt-1/no-coverage + attempt-2/coverage.out (ci=success) -> selected
case9="$work/case9"
mkdir -p "$case9/inputs/attempt-1" "$case9/inputs/attempt-2"
: > "$case9/inputs/attempt-1/no-coverage"
printf 'fresh-attempt-2\n' > "$case9/inputs/attempt-2/coverage.out"
out9=$(sh "$script" select "$case9/inputs" success "$case9/dest.out" 2>/dev/null)
rc9=$?
if [ "$rc9" -eq 0 ] && [ "$out9" = "selected" ] &&
	cmp -s "$case9/inputs/attempt-2/coverage.out" "$case9/dest.out"; then
	pass "select picks attempt-2 coverage.out after earlier attempt-1 no-coverage"
else
	fail "select picks attempt-2 coverage.out after earlier attempt-1 no-coverage"
fi

# 10. select: missing dir or latest no-coverage fails closed when ci=success
case10a="$work/case10a"
case10b="$work/case10b"
mkdir -p "$case10b/inputs/attempt-1"
: > "$case10b/inputs/attempt-1/no-coverage"
if ! sh "$script" select "$case10a/missing" success "$case10a/dest.out" >/dev/null 2>&1 &&
	! sh "$script" select "$case10b/inputs" success "$case10b/dest.out" >/dev/null 2>&1; then
	pass "select fails closed when ci=success lacks a valid latest coverage profile"
else
	fail "select fails closed when ci=success lacks a valid latest coverage profile"
fi

# 11. select: missing dir when ci=failure -> skipped
case11="$work/case11"
out11=$(sh "$script" select "$case11/missing" failure "$case11/dest.out" 2>/dev/null)
rc11=$?
if [ "$rc11" -eq 0 ] && [ "$out11" = "skipped" ] && [ ! -e "$case11/dest.out" ]; then
	pass "select skips gracefully when inputs dir is missing and ci=failure"
else
	fail "select skips gracefully when inputs dir is missing and ci=failure"
fi

# 12. Repo config/workflow structural assertions (skipped in tmpdir_guard throwaway copies)
if [ -f "$root/.octocov.yml" ] && [ -f "$root/.github/workflows/ci.yml" ]; then
	if grep -qE "^[[:space:]]*if:[[:space:]]*github\.event_name == 'pull_request'" "$root/.octocov.yml" &&
		grep -qE "^[[:space:]]*if:[[:space:]]*github\.event_name == 'push' && is_default_branch" "$root/.octocov.yml" &&
		! grep -qE '^[[:space:]]*acceptable:' "$root/.octocov.yml"; then
		pass ".octocov.yml uses event-based conditions and sets no acceptable gates"
	else
		fail ".octocov.yml uses event-based conditions and sets no acceptable gates"
	fi

	ci_yml="$root/.github/workflows/ci.yml"
	if grep -qE 'uses:[[:space:]]*actions/github-script@[0-9a-f]{40}' "$ci_yml" &&
		grep -q 'ACTIONS_RUNTIME_TOKEN' "$ci_yml" &&
		grep -q 'ACTIONS_RESULTS_URL' "$ci_yml" &&
		grep -q 'scripts/octocov_ci.sh stage' "$ci_yml" &&
		grep -q 'scripts/octocov_ci.sh select' "$ci_yml" &&
		[ "$(grep -cE '^[[:space:]]*persist-credentials:[[:space:]]*false' "$ci_yml")" -ge 2 ] &&
		awk '
			/^  ci:/ { in_ci=1; next }
			/^  [a-zA-Z0-9_-]+:/ { if (in_ci) exit 0 }
			in_ci && /^    permissions:/ { bad=1 }
			END { exit bad ? 1 : 0 }
		' "$ci_yml" &&
		awk '
			/^  octocov:/ { in_octo=1; next }
			/^  [a-zA-Z0-9_-]+:/ { if (in_octo) in_octo=0 }
			in_octo && /pull-requests:[[:space:]]*write/ { pr=1 }
			in_octo && /actions:[[:space:]]*write/ { act=1 }
			END { exit (pr && act) ? 0 : 1 }
		' "$ci_yml"; then
		pass ".github/workflows/ci.yml isolates octocov permissions and invokes github-script"
	else
		fail ".github/workflows/ci.yml isolates octocov permissions and invokes github-script"
	fi
fi

echo
echo "$checks checks, $failures failures"
[ "$failures" -eq 0 ]
