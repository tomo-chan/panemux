#!/bin/sh
# Stage and select attempt-scoped Go coverage inputs passed from the `ci` job
# to the downstream `octocov` job.

set -eu

usage() {
	echo "usage: $0 stage <gotest-outcome> <coverage-file> <run-attempt> <out-root>" >&2
	echo "       $0 select <inputs-dir> <ci-result> <dest-file>" >&2
	exit 1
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

	case "$attempt" in
	'' | *[!0-9]*)
		echo "octocov_ci: invalid run attempt '$attempt'" >&2
		exit 1
		;;
	esac
	if [ "$attempt" -le 0 ]; then
		echo "octocov_ci: run attempt must be positive, got '$attempt'" >&2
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
	[ $# -eq 3 ] || usage
	inputs_dir=$1
	ci_result=$2
	dest_file=$3

	latest_dir=''
	latest_attempt=0
	if [ -d "$inputs_dir" ]; then
		for dir in "$inputs_dir"/attempt-*; do
			[ -d "$dir" ] || continue
			attempt=${dir##*-}
			case "$attempt" in
			'' | *[!0-9]*) continue ;;
			esac
			if [ "$attempt" -gt "$latest_attempt" ]; then
				latest_attempt=$attempt
				latest_dir=$dir
			fi
		done
	fi

	if [ -n "$latest_dir" ] && [ -f "$latest_dir/coverage.out" ]; then
		cp "$latest_dir/coverage.out" "$dest_file"
		echo "selected"
		exit 0
	fi

	if [ "$ci_result" = "success" ]; then
		echo "octocov_ci: ci succeeded but no Go coverage profile was uploaded" >&2
		exit 1
	fi

	echo "skipped"
	exit 0
	;;
*)
	usage
	;;
esac
