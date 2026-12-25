#!/bin/sh
# Tests for scripts/octocov_ci.sh (staging, expected-attempt selection,
# sentinel handling, and workflow/config structural invariants).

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

write_valid_metric() {
	file=$1
	value=${2:-1}
	case "$(basename "$file")" in
	frontend-coverage.json) key=frontend_coverage_breakdown ;;
	go-coverage-blocks.json) key=go_unexecuted_blocks ;;
	a11y-violations.json) key=a11y_violation_nodes ;;
	test-suites.json) key=test_counts_and_suite_times ;;
	*) return 1 ;;
	esac
	printf '{"key":"%s","name":"Metric set","metrics":[{"key":"m","name":"M","value":%s,"unit":" tests"}]}
' 		"$key" "$value" > "$file"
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

# 5. select: single attempt-1/coverage.out with expected=1 (ci=success)
case5="$work/case5"
mkdir -p "$case5/inputs/attempt-1"
printf 'mode: set\na.go:1.1,1.2 1 1\n' > "$case5/inputs/attempt-1/coverage.out"
out5=$(sh "$script" select "$case5/inputs" success 1 "$case5/dest.out" 2>/dev/null)
rc5=$?
if [ "$rc5" -eq 0 ] && [ "$out5" = "selected" ] &&
	cmp -s "$case5/inputs/attempt-1/coverage.out" "$case5/dest.out"; then
	pass "select picks matching attempt-1 coverage.out when ci succeeded"
else
	fail "select picks matching attempt-1 coverage.out when ci succeeded"
fi

# 6. select: selects exact expected attempt (attempt-2 or attempt-10), never another attempt
case6="$work/case6"
mkdir -p "$case6/inputs/attempt-1" "$case6/inputs/attempt-2" "$case6/inputs/attempt-10"
printf 'attempt-1\n' > "$case6/inputs/attempt-1/coverage.out"
printf 'attempt-2\n' > "$case6/inputs/attempt-2/coverage.out"
printf 'attempt-10\n' > "$case6/inputs/attempt-10/coverage.out"
out6a=$(sh "$script" select "$case6/inputs" success 10 "$case6/dest10.out" 2>/dev/null)
rc6a=$?
out6b=$(sh "$script" select "$case6/inputs" success 2 "$case6/dest2.out" 2>/dev/null)
rc6b=$?
if [ "$rc6a" -eq 0 ] && [ "$out6a" = "selected" ] &&
	cmp -s "$case6/inputs/attempt-10/coverage.out" "$case6/dest10.out" &&
	[ "$rc6b" -eq 0 ] && [ "$out6b" = "selected" ] &&
	cmp -s "$case6/inputs/attempt-2/coverage.out" "$case6/dest2.out"; then
	pass "select picks exact expected ci attempt even when higher or lower attempts exist"
else
	fail "select picks exact expected ci attempt even when higher or lower attempts exist"
fi

# 7. select: missing expected attempt-2 does NOT fall back to stale attempt-1 (ci=failure -> skipped)
case7="$work/case7"
mkdir -p "$case7/inputs/attempt-1"
printf 'stale-attempt-1\n' > "$case7/inputs/attempt-1/coverage.out"
out7=$(sh "$script" select "$case7/inputs" failure 2 "$case7/dest.out" 2>/dev/null)
rc7=$?
if [ "$rc7" -eq 0 ] && [ "$out7" = "skipped" ] && [ ! -e "$case7/dest.out" ]; then
	pass "select refuses stale attempt-1 profile when latest ci attempt-2 artifact is missing"
else
	fail "select refuses stale attempt-1 profile when latest ci attempt-2 artifact is missing"
fi

# 8. select: missing expected attempt-2 fails closed when ci=success even if attempt-1 exists
case8="$work/case8"
mkdir -p "$case8/inputs/attempt-1"
printf 'stale-attempt-1\n' > "$case8/inputs/attempt-1/coverage.out"
if ! sh "$script" select "$case8/inputs" success 2 "$case8/dest.out" >/dev/null 2>&1 &&
	[ ! -e "$case8/dest.out" ]; then
	pass "select fails closed when ci=success and expected attempt-2 artifact is missing"
else
	fail "select fails closed when ci=success and expected attempt-2 artifact is missing"
fi

# 9. select: attempt-1/coverage.out + attempt-2/no-coverage (ci=failure, expected=2) -> skipped
case9="$work/case9"
mkdir -p "$case9/inputs/attempt-1" "$case9/inputs/attempt-2"
printf 'stale-attempt-1\n' > "$case9/inputs/attempt-1/coverage.out"
: > "$case9/inputs/attempt-2/no-coverage"
out9=$(sh "$script" select "$case9/inputs" failure 2 "$case9/dest.out" 2>/dev/null)
rc9=$?
if [ "$rc9" -eq 0 ] && [ "$out9" = "skipped" ] && [ ! -e "$case9/dest.out" ]; then
	pass "select refuses stale attempt-1 profile when latest attempt-2 has no-coverage sentinel"
else
	fail "select refuses stale attempt-1 profile when latest attempt-2 has no-coverage sentinel"
fi

# 10. select: attempt-1/no-coverage + attempt-2/coverage.out (ci=success, expected=2) -> selected
case10="$work/case10"
mkdir -p "$case10/inputs/attempt-1" "$case10/inputs/attempt-2"
: > "$case10/inputs/attempt-1/no-coverage"
printf 'fresh-attempt-2\n' > "$case10/inputs/attempt-2/coverage.out"
out10=$(sh "$script" select "$case10/inputs" success 2 "$case10/dest.out" 2>/dev/null)
rc10=$?
if [ "$rc10" -eq 0 ] && [ "$out10" = "selected" ] &&
	cmp -s "$case10/inputs/attempt-2/coverage.out" "$case10/dest.out"; then
	pass "select picks attempt-2 coverage.out after earlier attempt-1 no-coverage"
else
	fail "select picks attempt-2 coverage.out after earlier attempt-1 no-coverage"
fi

# 11. select: empty/invalid expected attempt fails closed on ci=success and skips on ci=failure
case11="$work/case11"
mkdir -p "$case11/inputs/attempt-1"
printf 'stale-attempt-1\n' > "$case11/inputs/attempt-1/coverage.out"
empty_ok=1
for bad_exp in "" 0 abc; do
	if sh "$script" select "$case11/inputs" success "$bad_exp" "$case11/dest-succ.out" >/dev/null 2>&1; then
		empty_ok=0
	fi
	out11=$(sh "$script" select "$case11/inputs" failure "$bad_exp" "$case11/dest-fail.out" 2>/dev/null)
	rc11=$?
	if [ "$rc11" -ne 0 ] || [ "$out11" != "skipped" ] || [ -e "$case11/dest-fail.out" ]; then
		empty_ok=0
	fi
done
if [ "$empty_ok" -eq 1 ]; then
	pass "select handles missing/invalid expected attempt safely without falling back"
else
	fail "select handles missing/invalid expected attempt safely without falling back"
fi

# 12. select: missing inputs dir fails closed on ci=success and skips on ci=failure
case12="$work/case12"
out12=$(sh "$script" select "$case12/missing" failure 1 "$case12/dest.out" 2>/dev/null)
rc12=$?
if [ "$rc12" -eq 0 ] && [ "$out12" = "skipped" ] && [ ! -e "$case12/dest.out" ] &&
	! sh "$script" select "$case12/missing" success 1 "$case12/dest.out" >/dev/null 2>&1; then
	pass "select handles missing inputs dir properly for ci=success vs ci=failure"
else
	fail "select handles missing inputs dir properly for ci=success vs ci=failure"
fi

if command -v python3 >/dev/null 2>&1; then
# 12a. stage: a complete custom-metrics directory is copied with fixed filenames only
case12a="$work/case12a"
mkdir -p "$case12a/out" "$case12a/metrics"
printf 'mode: atomic\nexample.go:1.1,2.2 1 1\n' > "$case12a/coverage.out"
for f in frontend-coverage.json go-coverage-blocks.json a11y-violations.json test-suites.json; do
	write_valid_metric "$case12a/metrics/$f"
done
printf '{"key":"extra"}\n' > "$case12a/metrics/extra.json"
if sh "$script" stage success "$case12a/coverage.out" 3 "$case12a/out" "$case12a/metrics" >/dev/null 2>&1 &&
	[ -f "$case12a/out/attempt-3/custom-metrics/frontend-coverage.json" ] &&
	[ -f "$case12a/out/attempt-3/custom-metrics/go-coverage-blocks.json" ] &&
	[ -f "$case12a/out/attempt-3/custom-metrics/a11y-violations.json" ] &&
	[ -f "$case12a/out/attempt-3/custom-metrics/test-suites.json" ] &&
	[ ! -e "$case12a/out/attempt-3/custom-metrics/extra.json" ]; then
	pass "stage copies the four custom metrics files and no extras"
else
	fail "stage copies the four custom metrics files and no extras"
fi

# 12b. stage: an incomplete custom-metrics directory copies the available fixed files
case12b="$work/case12b"
mkdir -p "$case12b/out" "$case12b/metrics"
printf 'mode: atomic\nexample.go:1.1,2.2 1 1\n' > "$case12b/coverage.out"
write_valid_metric "$case12b/metrics/frontend-coverage.json"
if sh "$script" stage success "$case12b/coverage.out" 3 "$case12b/out" "$case12b/metrics" >/dev/null 2>&1 &&
	[ -f "$case12b/out/attempt-3/custom-metrics/frontend-coverage.json" ] &&
	[ ! -e "$case12b/out/attempt-3/custom-metrics/go-coverage-blocks.json" ]; then
	pass "stage copies available custom metrics without requiring a complete set"
else
	fail "stage copies available custom metrics without requiring a complete set"
fi

# 12c. select: copies the exact attempt's custom metrics beside coverage.out
case12c="$work/case12c"
mkdir -p "$case12c/inputs/attempt-1/custom-metrics" "$case12c/inputs/attempt-2/custom-metrics" "$case12c/dest-metrics"
printf 'attempt-2\n' > "$case12c/inputs/attempt-2/coverage.out"
printf 'stale\n' > "$case12c/inputs/attempt-1/coverage.out"
for f in frontend-coverage.json go-coverage-blocks.json a11y-violations.json test-suites.json; do
	write_valid_metric "$case12c/inputs/attempt-2/custom-metrics/$f" 2
	write_valid_metric "$case12c/inputs/attempt-1/custom-metrics/$f" 1
done
out12c=$(sh "$script" select "$case12c/inputs" success 2 "$case12c/dest.out" "$case12c/dest-metrics" 2>/dev/null)
rc12c=$?
if [ "$rc12c" -eq 0 ] && [ "$out12c" = "selected" ] &&
	grep -q '"value":2' "$case12c/dest-metrics/frontend-coverage.json" &&
	grep -q '"value":2' "$case12c/dest-metrics/test-suites.json"; then
	pass "select copies custom metrics from the exact expected attempt"
else
	fail "select copies custom metrics from the exact expected attempt"
fi

# 12d. select: missing custom metrics are informational omissions, not octocov failures
case12d="$work/case12d"
mkdir -p "$case12d/inputs/attempt-2" "$case12d/dest-metrics"
printf 'attempt-2\n' > "$case12d/inputs/attempt-2/coverage.out"
if sh "$script" select "$case12d/inputs" success 2 "$case12d/dest.out" "$case12d/dest-metrics" >/dev/null 2>&1 &&
	sh "$script" select "$case12d/inputs" failure 2 "$case12d/dest.out" "$case12d/dest-metrics" >/dev/null 2>&1 &&
	[ ! -e "$case12d/dest-metrics/frontend-coverage.json" ]; then
	pass "select treats missing custom metrics as informational omissions"
else
	fail "select treats missing custom metrics as informational omissions"
fi

# 12e. select: an incomplete custom-metrics artifact copies the available files
case12e="$work/case12e"
mkdir -p "$case12e/inputs/attempt-2/custom-metrics" "$case12e/dest-metrics"
printf 'attempt-2\n' > "$case12e/inputs/attempt-2/coverage.out"
write_valid_metric "$case12e/inputs/attempt-2/custom-metrics/frontend-coverage.json" 3
if sh "$script" select "$case12e/inputs" failure 2 "$case12e/dest.out" "$case12e/dest-metrics" >/dev/null 2>&1 &&
	grep -q '"value":3' "$case12e/dest-metrics/frontend-coverage.json" &&
	[ ! -e "$case12e/dest-metrics/go-coverage-blocks.json" ]; then
	pass "select copies a partial custom-metrics artifact"
else
	fail "select copies a partial custom-metrics artifact"
fi

# 12f. select: a symlinked custom-metrics directory is not followed
case12f="$work/case12f"
mkdir -p "$case12f/inputs/attempt-2" "$case12f/real-metrics" "$case12f/dest-metrics"
printf 'attempt-2\n' > "$case12f/inputs/attempt-2/coverage.out"
for f in frontend-coverage.json go-coverage-blocks.json a11y-violations.json test-suites.json; do
	write_valid_metric "$case12f/real-metrics/$f"
done
ln -s "$case12f/real-metrics" "$case12f/inputs/attempt-2/custom-metrics"
if sh "$script" select "$case12f/inputs" failure 2 "$case12f/dest.out" "$case12f/dest-metrics" >/dev/null 2>&1 &&
	[ ! -e "$case12f/dest-metrics/frontend-coverage.json" ]; then
	pass "select ignores a symlinked custom-metrics directory"
else
	fail "select ignores a symlinked custom-metrics directory"
fi

# 12g. stage: oversized metric files are skipped before artifact upload
case12g="$work/case12g"
mkdir -p "$case12g/out" "$case12g/metrics"
printf 'mode: atomic\nexample.go:1.1,2.2 1 1\n' > "$case12g/coverage.out"
for f in frontend-coverage.json go-coverage-blocks.json a11y-violations.json test-suites.json; do
	write_valid_metric "$case12g/metrics/$f"
done
dd if=/dev/zero of="$case12g/metrics/test-suites.json" bs=262145 count=1 >/dev/null 2>&1
python3 - "$case12g/metrics/go-coverage-blocks.json" <<'PYEOF'
from pathlib import Path
import sys

path = Path(sys.argv[1])
data = path.read_bytes()
padding = 262144 - len(data)
if padding < 0:
    raise SystemExit("valid metric fixture already exceeds 256 KiB")
path.write_bytes(data + b" " * padding)
PYEOF
if sh "$script" stage success "$case12g/coverage.out" 3 "$case12g/out" "$case12g/metrics" >/dev/null 2>&1 &&
	[ -f "$case12g/out/attempt-3/custom-metrics/frontend-coverage.json" ] &&
	[ -f "$case12g/out/attempt-3/custom-metrics/go-coverage-blocks.json" ] &&
	[ ! -e "$case12g/out/attempt-3/custom-metrics/test-suites.json" ]; then
	pass "stage skips oversized custom metrics files but accepts the 256 KiB boundary"
else
	fail "stage skips oversized custom metrics files but accepts the 256 KiB boundary"
fi

# 12h. stage: an individually symlinked metric file is not followed
case12h="$work/case12h"
mkdir -p "$case12h/out" "$case12h/metrics"
printf 'mode: atomic
example.go:1.1,2.2 1 1
' > "$case12h/coverage.out"
printf 'target
' > "$case12h/target.json"
write_valid_metric "$case12h/metrics/frontend-coverage.json"
ln -s "$case12h/target.json" "$case12h/metrics/go-coverage-blocks.json"
if sh "$script" stage success "$case12h/coverage.out" 3 "$case12h/out" "$case12h/metrics" >/dev/null 2>&1 &&
	[ -f "$case12h/out/attempt-3/custom-metrics/frontend-coverage.json" ] &&
	[ ! -e "$case12h/out/attempt-3/custom-metrics/go-coverage-blocks.json" ]; then
	pass "stage ignores an individually symlinked custom metric file"
else
	fail "stage ignores an individually symlinked custom metric file"
fi

# 12i. stage: crafted metric JSON is omitted individually before upload
case12i="$work/case12i"
mkdir -p "$case12i/out" "$case12i/metrics"
printf 'mode: atomic
example.go:1.1,2.2 1 1
' > "$case12i/coverage.out"
cat > "$case12i/metrics/frontend-coverage.json" <<'JSON'
{"key":"frontend_coverage_breakdown","name":"Metric set","metrics":[{"key":"m","name":"M","value":1,"unit":" tests"}],"acceptables":["current.m < 2"]}
JSON
cat > "$case12i/metrics/go-coverage-blocks.json" <<'JSON'
{"key":"go_unexecuted_blocks","name":"Metric set","metrics":[{"key":"m","name":"M","value":1,"unit":" tests"},{"key":"m","name":"M","value":2,"unit":" tests"}]}
JSON
printf '{"key":' > "$case12i/metrics/a11y-violations.json"
write_valid_metric "$case12i/metrics/test-suites.json" 4
if sh "$script" stage success "$case12i/coverage.out" 3 "$case12i/out" "$case12i/metrics" >/dev/null 2>&1 &&
	[ ! -e "$case12i/out/attempt-3/custom-metrics/frontend-coverage.json" ] &&
	[ ! -e "$case12i/out/attempt-3/custom-metrics/go-coverage-blocks.json" ] &&
	[ ! -e "$case12i/out/attempt-3/custom-metrics/a11y-violations.json" ] &&
	[ -f "$case12i/out/attempt-3/custom-metrics/test-suites.json" ]; then
	pass "stage omits acceptables duplicate-key and malformed metric JSON individually"
else
	fail "stage omits acceptables duplicate-key and malformed metric JSON individually"
fi

# 12j. select: crafted or multi-line display metric JSON is omitted individually
case12j="$work/case12j"
mkdir -p "$case12j/inputs/attempt-2/custom-metrics" "$case12j/dest-metrics"
printf 'attempt-2
' > "$case12j/inputs/attempt-2/coverage.out"
cat > "$case12j/inputs/attempt-2/custom-metrics/frontend-coverage.json" <<'JSON'
{"key":"frontend_coverage_breakdown","name":"Metric set","metrics":[{"key":"m","name":"safe

**injected**","value":1,"unit":" tests"}]}
JSON
cat > "$case12j/inputs/attempt-2/custom-metrics/a11y-violations.json" <<'JSON'
{"key":"a11y_violation_nodes","name":"Metric set","metrics":[{"key":"m","name":"M","value":1,"unit":" tests"}],"acceptables":["current.m < 2"]}
JSON
write_valid_metric "$case12j/inputs/attempt-2/custom-metrics/test-suites.json" 5
if sh "$script" select "$case12j/inputs" success 2 "$case12j/dest.out" "$case12j/dest-metrics" >/dev/null 2>&1 &&
	[ ! -e "$case12j/dest-metrics/frontend-coverage.json" ] &&
	[ ! -e "$case12j/dest-metrics/a11y-violations.json" ] &&
	[ -f "$case12j/dest-metrics/test-suites.json" ]; then
	pass "select omits multi-line display and acceptables metric JSON while keeping valid sets"
else
	fail "select omits multi-line display and acceptables metric JSON while keeping valid sets"
fi

else
	echo "SKIP custom metric copy/validation tests: python3 unavailable"
fi

# 13. sanitize-config: expands ${GITHUB_REPOSITORY} and rejects other $ or env references
case13="$work/case13"
mkdir -p "$case13"
cat > "$case13/valid.yml" <<'YAML'
# octocov config
comment:
  if: github.event_name == 'pull_request'
diff:
  datastores:
    - artifact://${GITHUB_REPOSITORY}
report:
  if: github.event_name == 'push' && is_default_branch
  datastores:
    - artifact://${GITHUB_REPOSITORY}
YAML
if sh "$script" sanitize-config "$case13/valid.yml" "tomo-chan/panemux" "$case13/out.yml" >/dev/null 2>&1 &&
	grep -q 'artifact://tomo-chan/panemux' "$case13/out.yml" &&
	! grep -q '\$' "$case13/out.yml"; then
	pass "sanitize-config expands GITHUB_REPOSITORY and accepts safe config"
else
	fail "sanitize-config expands GITHUB_REPOSITORY and accepts safe config"
fi

bad_cfg_ok=1
cat > "$case13/dollar.yml" <<'YAML'
comment:
  message: "token=${OCTOCOV_GITHUB_TOKEN}"
diff:
  datastores:
    - artifact://${GITHUB_REPOSITORY}
YAML
cat > "$case13/bare_dollar.yml" <<'YAML'
comment:
  message: "runtime=$ACTIONS_RUNTIME_TOKEN"
YAML
cat > "$case13/env_dot.yml" <<'YAML'
comment:
  if: env.OCTOCOV_GITHUB_TOKEN != ""
YAML
cat > "$case13/env_bracket.yml" <<'YAML'
viewer:
  links:
    coverage: env['ACTIONS_RUNTIME_TOKEN']
YAML
for bad_cfg in "$case13/dollar.yml" "$case13/bare_dollar.yml" "$case13/env_dot.yml" "$case13/env_bracket.yml" "$case13/missing.yml"; do
	rm -f "$case13/bad-out.yml"
	if sh "$script" sanitize-config "$bad_cfg" "tomo-chan/panemux" "$case13/bad-out.yml" >/dev/null 2>&1 ||
		[ -e "$case13/bad-out.yml" ]; then
		bad_cfg_ok=0
	fi
done
for bad_repo in "noslash" "owner/repo/extra" "owner/repo;rm" ""; do
	rm -f "$case13/bad-repo-out.yml"
	if sh "$script" sanitize-config "$case13/valid.yml" "$bad_repo" "$case13/bad-repo-out.yml" >/dev/null 2>&1 ||
		[ -e "$case13/bad-repo-out.yml" ]; then
		bad_cfg_ok=0
	fi
done
if [ "$bad_cfg_ok" -eq 1 ]; then
	pass "sanitize-config rejects unapproved $, env expressions, missing files, and invalid repo names"
else
	fail "sanitize-config rejects unapproved $, env expressions, missing files, and invalid repo names"
fi

# 14. Repo config/workflow structural assertions (skipped in tmpdir_guard throwaway copies)
if [ -f "$root/.octocov.yml" ] && [ -f "$root/.github/workflows/ci.yml" ]; then
	ci_yml="$root/.github/workflows/ci.yml"
	octo_yml_ok=1
	octo_yaml_mode="skipped"
	if ! command -v ruby >/dev/null 2>&1; then
		if [ "${CI:-}" = "true" ]; then
			echo "ERROR: ruby is required in CI to validate .octocov.yml" >&2
			octo_yml_ok=0
		else
			echo "SKIP: .octocov.yml YAML parse check (ruby not found)" >&2
		fi
	else
		octo_yaml_mode="parsed"
		if ! ruby -ryaml -e '
			cfg = YAML.load_file(ARGV[0])
			ci = YAML.load_file(ARGV[1])
			abort("not a mapping") unless cfg.is_a?(Hash) && ci.is_a?(Hash)
			abort("unexpected coverage.paths") unless cfg.dig("coverage", "paths") == ["coverage.out"]
			abort("missing codeToTestRatio.code") unless cfg.dig("codeToTestRatio", "code").is_a?(Array) && !cfg.dig("codeToTestRatio", "code").empty?
			abort("missing codeToTestRatio.test") unless cfg.dig("codeToTestRatio", "test").is_a?(Array) && !cfg.dig("codeToTestRatio", "test").empty?
			steps = cfg.dig("testExecutionTime", "steps")
			abort("missing testExecutionTime.steps") unless steps.is_a?(Array) && !steps.empty?
			ci_step_names = (ci.dig("jobs", "ci", "steps") || []).filter_map { |s| s["name"] }
			missing_steps = steps - ci_step_names
			abort("unknown testExecutionTime.steps: #{missing_steps.inspect}") unless missing_steps.empty?
			abort("unexpected acceptable") if cfg.dig("coverage", "acceptable") || cfg.dig("codeToTestRatio", "acceptable") || cfg.dig("testExecutionTime", "acceptable")
			abort("unexpected summary") if cfg.key?("summary")
			abort("bad comment.if") unless cfg.dig("comment", "if") == "github.event_name == '\''pull_request'\''"
			abort("bad comment.updatePrevious") unless cfg.dig("comment", "updatePrevious") == true
			abort("bad diff.datastores") unless cfg.dig("diff", "datastores") == ["artifact://${GITHUB_REPOSITORY}"]
			abort("bad report.if") unless cfg.dig("report", "if") == "github.event_name == '\''push'\'' && is_default_branch"
			abort("bad report.datastores") unless cfg.dig("report", "datastores") == ["artifact://${GITHUB_REPOSITORY}"]
		' "$root/.octocov.yml" "$ci_yml"; then
			octo_yml_ok=0
		fi
	fi
	if [ "$octo_yml_ok" -eq 1 ] &&
		sh "$script" sanitize-config "$root/.octocov.yml" "tomo-chan/panemux" "$work/repo-sanitized.yml" >/dev/null 2>&1 &&
		grep -qE "^[[:space:]]*if:[[:space:]]*github\.event_name == 'pull_request'" "$root/.octocov.yml" &&
		grep -qE "^[[:space:]]*if:[[:space:]]*github\.event_name == 'push' && is_default_branch" "$root/.octocov.yml" &&
		! grep -qE '^[[:space:]]*acceptable:' "$root/.octocov.yml"; then
		if [ "$octo_yaml_mode" = "parsed" ]; then
			pass ".octocov.yml parses cleanly, validates report/diff datastores and ci step names, and passes sanitize-config"
		else
			pass ".octocov.yml passes grep checks and sanitize-config (YAML parse skipped: ruby not found)"
		fi
	else
		fail ".octocov.yml parses cleanly, validates report/diff datastores and ci step names, and passes sanitize-config"
	fi

	env_filter_ok=1
	if ! command -v node >/dev/null 2>&1; then
		if [ "${CI:-}" = "true" ]; then
			echo "ERROR: node is required in CI to validate octocov env filter" >&2
			env_filter_ok=0
		else
			echo "SKIP: octocov env filter JS check (node not found)" >&2
		fi
	else
		filter_js="$(awk '
			/const ALLOWED_PREFIXES =/ { capture=1 }
			/await exec\.exec/ { capture=0 }
			capture { print }
		' "$ci_yml")"
		if [ -z "$filter_js" ] || ! node -e '
			const buildEnv = new Function(process.argv[1] + "\nreturn env;");
			const baseEnv = {
				CI: "true",
				GITHUB_ACTIONS: "true",
				RUNNER_TEMP: "/tmp/runner",
				PATH: "/usr/bin",
				OCTOCOV_GITHUB_TOKEN: "gh_tok",
				ACTIONS_RUNTIME_TOKEN: "art_tok",
				ACTIONS_RESULTS_URL: "https://results.example",
				OCTOCOV_CUSTOM_METRICS_FRONTEND_COVERAGE: "/tmp/runner/frontend-coverage.json",
				"INPUT_GITHUB-TOKEN": "leak_input",
				UNRELATED_SECRET: "leak_secret",
			};
			process.env = { ...baseEnv };
			const envWithCI = buildEnv();
			const required = ["CI", "GITHUB_ACTIONS", "RUNNER_TEMP", "PATH", "OCTOCOV_GITHUB_TOKEN", "ACTIONS_RUNTIME_TOKEN", "ACTIONS_RESULTS_URL", "OCTOCOV_CUSTOM_METRICS_FRONTEND_COVERAGE"];
			for (const key of required) {
				if (!envWithCI[key]) process.exit(1);
			}
			if (envWithCI.CI !== "true") process.exit(2);
			if ("INPUT_GITHUB-TOKEN" in envWithCI || "UNRELATED_SECRET" in envWithCI) process.exit(3);
			process.env = { ...baseEnv };
			delete process.env.CI;
			const envFallback = buildEnv();
			if (envFallback.CI !== "true") process.exit(4);
		' "$filter_js"; then
			env_filter_ok=0
		fi
	fi
	if [ "$env_filter_ok" -eq 1 ] &&
		grep -qE 'uses:[[:space:]]*actions/github-script@[0-9a-f]{40}' "$ci_yml" &&
		grep -q 'ACTIONS_RUNTIME_TOKEN' "$ci_yml" &&
		grep -q 'ACTIONS_RESULTS_URL' "$ci_yml" &&
		grep -q "'CI'" "$ci_yml" &&
		grep -q 'scripts/octocov_ci.sh stage' "$ci_yml" &&
		grep -q 'scripts/octocov_ci.sh select' "$ci_yml" &&
		grep -q 'scripts/octocov_ci.sh sanitize-config' "$ci_yml" &&
		grep -q 'scripts/octocov_metrics.py' "$ci_yml" &&
		grep -q 'continue-on-error: true' "$ci_yml" &&
		grep -q 'PLAYWRIGHT_JSON_OUTPUT_FILE' "$ci_yml" &&
		grep -q 'PLAYWRIGHT_HTML_OPEN=never' "$ci_yml" &&
		grep -q -- '--reporter=github,html,json' "$ci_yml" &&
		grep -q 'OCTOCOV_CUSTOM_METRICS_' "$ci_yml" &&
		grep -q 'octocov-custom-metrics' "$ci_yml" &&
		grep -q 'needs.ci.outputs.run_attempt' "$ci_yml" &&
		grep -q 'GITHUB_RUN_ATTEMPT' "$ci_yml" &&
		grep -q 'github.event.pull_request.head.repo.full_name == github.repository' "$ci_yml" &&
		! grep -q 'github.event.pull_request.base.sha' "$ci_yml" &&
		grep -q 'ALLOWED_PREFIXES' "$ci_yml" &&
		[ "$(grep -cE '^[[:space:]]*persist-credentials:[[:space:]]*false' "$ci_yml")" -ge 2 ] &&
		awk '
			/^  ci:/ { in_ci=1; next }
			/^  [a-zA-Z0-9_-]+:/ { if (in_ci) exit 0 }
			in_ci && /^    permissions:/ { bad=1 }
			in_ci && /run_attempt: \$\{\{ steps\.meta\.outputs\.run_attempt \}\}/ { out_ok=1 }
			END { exit (!bad && out_ok) ? 0 : 1 }
		' "$ci_yml" &&
		awk '
			/^  octocov:/ { in_octo=1; next }
			/^  [a-zA-Z0-9_-]+:/ { if (in_octo) in_octo=0 }
			in_octo && /pull-requests:[[:space:]]*write/ { pr=1 }
			in_octo && /actions:[[:space:]]*write/ { act=1 }
			in_octo && /^[[:space:]]*GITHUB_TOKEN:/ { tok_bad=1 }
			END { exit (pr && act && !tok_bad) ? 0 : 1 }
		' "$ci_yml"; then
		pass ".github/workflows/ci.yml runs sanitized PR config on same-repo PRs without GITHUB_TOKEN in prepare"
	else
		fail ".github/workflows/ci.yml runs sanitized PR config on same-repo PRs without GITHUB_TOKEN in prepare"
	fi
fi

echo
echo "$checks checks, $failures failures"
[ "$failures" -eq 0 ]
