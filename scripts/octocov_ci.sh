#!/bin/sh
# Stage and select attempt-scoped Go coverage inputs passed from the `ci` job
# to the downstream `octocov` job.

set -eu

usage() {
	echo "usage: $0 stage <gotest-outcome> <coverage-file> <run-attempt> <out-root>" >&2
	echo "       $0 select <inputs-dir> <ci-result> <expected-attempt> <dest-file>" >&2
	echo "       $0 sanitize-config <in-file> <owner/repo> <out-file>" >&2
	exit 1
}

is_positive_int() {
	case "$1" in
	'' | *[!0-9]*) return 1 ;;
	esac
	[ "$1" -gt 0 ]
}

[ $# -ge 1 ] || usage
cmd=$1
shift

case "$cmd" in
stage)
	[ $# -eq 4 ] || usage
	gotest_outcome=$1
	cov_file=$2
	attempt=$3
	out_root=$4

	if ! is_positive_int "$attempt"; then
		echo "octocov_ci: invalid run attempt '$attempt'" >&2
		exit 1
	fi

	out_dir="$out_root/attempt-$attempt"
	mkdir -p "$out_dir"
	if [ "$gotest_outcome" = "success" ] && [ -f "$cov_file" ]; then
		cp "$cov_file" "$out_dir/coverage.out"
	else
		: > "$out_dir/no-coverage"
	fi
	;;
select)
	[ $# -eq 4 ] || usage
	inputs_dir=$1
	ci_result=$2
	expected_attempt=$3
	dest_file=$4

	if is_positive_int "$expected_attempt"; then
		expected_dir="$inputs_dir/attempt-$expected_attempt"
		if [ -f "$expected_dir/coverage.out" ]; then
			cp "$expected_dir/coverage.out" "$dest_file"
			echo "selected"
			exit 0
		fi
	fi

	if [ "$ci_result" = "success" ]; then
		echo "octocov_ci: ci succeeded but no Go coverage profile was found for attempt '$expected_attempt'" >&2
		exit 1
	fi

	echo "skipped"
	exit 0
	;;
sanitize-config)
	[ $# -eq 3 ] || usage
	in_file=$1
	repo=$2
	out_file=$3

	case "$repo" in
	*..*)
		echo "octocov_ci: invalid repository '$repo'" >&2
		exit 1
		;;
	esac
	if ! printf '%s\n' "$repo" | grep -qE '^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$'; then
		echo "octocov_ci: invalid repository '$repo'" >&2
		exit 1
	fi
	if [ ! -f "$in_file" ]; then
		echo "octocov_ci: missing config file '$in_file'" >&2
		exit 1
	fi

	tmp_out=$(mktemp "${TMPDIR:-/tmp}/panemux-octocov-cfg.XXXXXX") || exit 1
	trap 'rm -f "$tmp_out"' EXIT

	sed "s|\${GITHUB_REPOSITORY}|$repo|g" "$in_file" > "$tmp_out"
	if grep -q '\$' "$tmp_out"; then
		echo "octocov_ci: config '$in_file' contains unapproved \$ expansion" >&2
		exit 1
	fi
	if grep -vE '^[[:space:]]*#' "$tmp_out" | grep -qE '(^|[^A-Za-z0-9_])env([^A-Za-z0-9_]|$)'; then
		echo "octocov_ci: config '$in_file' references env expressions" >&2
		exit 1
	fi

	mv "$tmp_out" "$out_file"
	trap - EXIT
	;;
*)
	usage
	;;
esac
