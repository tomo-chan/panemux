#!/bin/sh
#
# Per-block coverage: issue #164, gate G4(d) in docs/engineering/quality-gates.md.
#
# `make coverage-go` gates on a statement percentage over a set of packages.
# That number cannot see an entire `if err != nil { ... }` body that no test
# ever enters, because the happy path around it carries the function well past
# the threshold on its own. Issue #164 found 28 such branches by hand in
# `internal/board` and `internal/server/board.go`, none of which the 80% gate
# had anything to say about. This script formalises the technique that found
# them:
#
#   Parse coverage.out, sum the execution count per unique block, and report
#   every block whose summed count is zero.
#
# SUMMING IS THE WHOLE CORRECTNESS ARGUMENT. `make coverage-go` runs one
# `go test` over nine package patterns with a shared `-coverpkg` list, so each
# package's test binary is linked against every gated package and emits its own
# entry for the same block. `internal/api/handler.go:1114.16,1123.3` appears
# nine times, with nine different counts. Reading the raw lines one at a time
# reports a block as unexecuted whenever ANY package's tests did not reach it,
# which on this repository is most of them.
#
# Go has no native branch coverage to defer to: golang/go#70306 is still an
# undecided proposal, and gobco — the visible third-party option — instruments
# one package at a time with no documented `-coverpkg` or `-race` story. This
# is not C1/MC/DC either. It does not ask whether every condition in a compound
# `if` was taken both ways; it asks whether the block ever ran at all, which is
# the class of gap #164 actually found.
#
# Usage:
#   make coverage-blocks                       # report: list every unexecuted block
#   sh scripts/coverage_blocks.sh --summary    # one line, printed by `make coverage-go`
#   COVERAGE_BLOCKS_BASE=origin/main make coverage-blocks   # the gate
#   sh scripts/coverage_blocks.sh --base origin/main --profile coverage.out
#
# THE GATE IS SCOPED TO THE DIFF, and that is a decision taken from the
# measurement rather than from taste. At the commit this was written on, the
# repository has ~275 unexecuted blocks out of 1801 (~375 statements of 2772);
# the figure moves by three between runs of the identical command, which is a
# finding in its own right — see decision D8 (docs/decisions/quality-gateway.md).
# A gate that failed on all of them would start red, and docs/engineering/quality-gates.md
# principle 4 says what happens to a gate that starts red: it gets routed
# around, taking the gates that do work with it. So the gate only speaks about
# blocks covering a line THIS BRANCH changed. It starts green, it never argues
# about code nobody touched, and it needs no second exclusion list to drift out
# of date. Decision D2 (docs/decisions/quality-gateway.md) scopes mutation testing to the diff for the same reason.
#
# COVERAGE_PKGS excludes whole packages by design, so a changed file can be
# absent from the profile entirely. The gate says so rather than reporting it as
# covered: "not measured" and "measured and executed" are different answers, and
# only one of them is evidence. The unit there is the package directory, not the
# file — a file holding only types or constants contributes no blocks and is not
# a gap.
#
# Escape hatches, both narrow before they are broad:
#   //coverage:exempt <reason>   on the block's opening line, or the line
#                               directly above it. A reason is required — a
#                               bare marker exempts nothing.
#   COVERAGE_BLOCKS_EXEMPT=1     the whole branch, from the CI label.
#
# Exit codes: 0 = passed, or had nothing to check; 1 = a block on a changed
# line never executed, or the check could not run.

set -u

panemux_script_dir=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)
. "$panemux_script_dir/diff_names.sh"

profile=coverage.out
base=${COVERAGE_BLOCKS_BASE:-}
summary_only=0

while [ $# -gt 0 ]; do
	case $1 in
	--profile)
		[ $# -ge 2 ] || {
			echo "coverage-blocks: --profile needs a file"
			exit 1
		}
		profile=$2
		shift 2
		;;
	--base)
		[ $# -ge 2 ] || {
			echo "coverage-blocks: --base needs a ref"
			exit 1
		}
		base=$2
		shift 2
		;;
	--summary)
		summary_only=1
		shift
		;;
	-h | --help)
		sed -n '2,60p' "$0" | sed 's/^#\{1,2\} \{0,1\}//'
		exit 0
		;;
	*)
		echo "coverage-blocks: unknown argument '$1'"
		exit 1
		;;
	esac
done

repo_root=$(git rev-parse --show-toplevel 2> /dev/null || pwd)

# "Could not check" is a failure, never a skip — the same rule scripts/efficacy.sh
# records. A missing profile is the likely shape of that here: someone wired
# this into CI without `make coverage-go` ahead of it, and a green job that
# measured nothing is exactly what a required check exists to rule out.
if [ ! -f "$profile" ]; then
	echo "coverage-blocks: ERROR — no coverage profile at '$profile'."
	echo "  Run 'make coverage-go' first, or pass --profile <file>."
	exit 1
fi

tmp=$(mktemp -d "${TMPDIR:-/tmp}/panemux-coverage-blocks.XXXXXX") || exit 1
trap 'rm -rf "$tmp"' EXIT

tab=$(printf '\t')

# The module path, so profile keys (`panemux/internal/api/handler.go`) become
# repository-relative paths (`internal/api/handler.go`) that a git diff and a
# `sed -n` can both use.
module=""
if [ -f "$repo_root/go.mod" ]; then
	module=$(awk '$1 == "module" { print $2; exit }' "$repo_root/go.mod")
fi

# Sum per unique block, then emit the zero-count ones as
# startLine<TAB>endLine<TAB>statements<TAB>file, plus a TOTALS line. The file
# comes last so a tab in the filename stays inside the final field instead of
# shifting the numeric fields.
#
# A profile line is `path:startLine.startCol,endLine.endCol numStmts count`.
# The two numeric trailing fields are matched at end-of-line rather than by
# splitting the line on whitespace: a filename may itself contain a tab or a
# space. The path is then matched by anchoring the position/extent suffix at
# the end rather than by splitting on ":", which would break on any path
# containing one.
awk -v module="$module" -v OFS="$tab" '
	NR == 1 && /^mode:/ { next }
	!match($0, /[ \t]+[0-9]+[ \t]+[0-9]+$/) { next }
	{
		key = substr($0, 1, RSTART - 1)
		rest = substr($0, RSTART)
		sub(/^[ \t]+/, "", rest)
		split(rest, fields, /[ \t]+/)
		if (!(key in stmts)) { order[++n] = key }
		stmts[key] = fields[1] + 0
		count[key] += fields[2] + 0
	}
	END {
		prefix = module "/"
		plen = length(prefix)
		zero = 0; zerostmts = 0; total = 0; totalstmts = 0
		for (i = 1; i <= n; i++) {
			key = order[i]
			total++
			totalstmts += stmts[key]
			if (count[key] != 0) continue
			zero++
			zerostmts += stmts[key]

			pos = match(key, /:[0-9]+\.[0-9]+,[0-9]+\.[0-9]+$/)
			if (pos == 0) continue
			file = substr(key, 1, pos - 1)
			span = substr(key, pos + 1)
			if (module != "" && substr(file, 1, plen) == prefix) {
				file = substr(file, plen + 1)
			}
			split(span, ends, ",")
			split(ends[1], a, ".")
			split(ends[2], b, ".")
			print a[1] + 0, b[1] + 0, stmts[key], file
		}
		print "TOTALS", zero, zerostmts, total, totalstmts > "/dev/stderr"
	}
' "$profile" 2> "$tmp/totals" | sort -t"$tab" -k4,4 -k1,1n > "$tmp/zero"

read -r _ zero_blocks zero_stmts total_blocks total_stmts < "$tmp/totals"

# A profile that describes no blocks at all is not a clean bill of health, it
# is a measurement that did not happen — a truncated file, a `go test` that
# built nothing, a profile from a different command. Same rule as above.
if [ "${total_blocks:-0}" -eq 0 ]; then
	echo "coverage-blocks: ERROR — '$profile' contains no coverage blocks."
	echo "  Either the profile is truncated or the test run measured nothing."
	exit 1
fi

headline="coverage-blocks: $zero_blocks of $total_blocks blocks never executed ($zero_stmts of $total_stmts statements)"

# ── Report modes ──────────────────────────────────────────────────────────────

# --summary wins over a base ref, and the ordering is load-bearing rather than
# stylistic. `make coverage-go` ends with this flag, `make coverage-blocks`
# depends on coverage-go, and the CI job sets COVERAGE_BLOCKS_BASE for the whole
# step — so with the base winning, coverage-go's last line would run the gate,
# a finding would abort coverage-go, and the failure would be reported against
# the coverage-percentage target instead of this one. It would also drag the
# gate inside `make check` for anyone who exported the variable, which
# DEVELOPMENT.md says it is deliberately not part of.
if [ "$summary_only" -eq 1 ]; then
	echo "$headline"
	exit 0
fi

if [ -z "$base" ]; then
	echo "$headline"
	if [ "$zero_blocks" -gt 0 ]; then
		echo
		awk -F"$tab" '
			function tailfile(  out, i) { out = $4; for (i = 5; i <= NF; i++) out = out "\t" $i; return out }
			{ file = tailfile() }
			file != last { printf "  %s\n", file; last = file }
			{ printf "    %s:%s-%s  %s stmt(s)\n", file, $1, $2, $3 }
		' "$tmp/zero"
		echo
		echo "  by file:"
		awk -F"$tab" '
			function tailfile(  out, i) { out = $4; for (i = 5; i <= NF; i++) out = out "\t" $i; return out }
			{ file = tailfile(); blocks[file]++; stmts[file] += $3 }
			END { for (f in blocks) printf "  %5d blocks %5d stmts  %s\n", blocks[f], stmts[f], f }
		' "$tmp/zero" | sort -k1,1rn -k3,3rn
	fi
	echo
	echo "  This is a report, not a gate. The gate runs against a base ref:"
	echo "    COVERAGE_BLOCKS_BASE=origin/main make coverage-blocks"
	exit 0
fi

# ── Gate mode ─────────────────────────────────────────────────────────────────

if ! git rev-parse --verify --quiet "$base" > /dev/null 2>&1; then
	echo "coverage-blocks: ERROR — base ref '$base' does not exist."
	echo "  Without it there is no diff to scope the gate to, so it cannot run."
	echo "  In CI this usually means the checkout lost 'fetch-depth: 0'."
	exit 1
fi

# Checked, not assumed. A failing `git merge-base` prints nothing, and an empty
# merge base makes the diff below error out and name no files — which lands in
# the "no Go implementation changed" branch and exits 0. That is a required
# check reporting green having measured nothing, the one shape the missing-profile
# and missing-ref paths above exist to rule out. `rev-parse --verify` does not
# cover it: in a clone whose history does not reach the merge base the ref
# itself resolves fine and only this command fails.
merge_base=$(git merge-base "$base" HEAD 2> /dev/null) || merge_base=""
if [ -z "$merge_base" ]; then
	echo "coverage-blocks: ERROR — no merge base between '$base' and HEAD."
	echo "  Without it there is no diff to scope the gate to, so it cannot run."
	echo "  In CI this usually means the checkout lost 'fetch-depth: 0'."
	exit 1
fi

# The directories the profile actually measured. COVERAGE_PKGS excludes whole
# packages by design — internal/session's real PTY / SSH / tmux transports among
# them — so a changed file can be absent from the profile entirely, and saying
# "every block was executed" about it is a claim this tool has no basis for.
#
# The unit is the DIRECTORY, not the file, and that distinction is what keeps
# this from being noise: a changed file holding only types, constants or an
# interface legitimately contributes no blocks, and its package is measured all
# the same. A package with no entries at all is the real case — nothing about it
# was measured.
awk -v module="$module" '
	NR == 1 && /^mode:/ { next }
	!match($0, /[ \t]+[0-9]+[ \t]+[0-9]+$/) { next }
	{
		key = substr($0, 1, RSTART - 1)
		pos = match(key, /:[0-9]+\.[0-9]+,[0-9]+\.[0-9]+$/)
		if (pos == 0) next
		file = substr(key, 1, pos - 1)
		if (module != "" && substr(file, 1, length(module) + 1) == module "/") {
			file = substr(file, length(module) + 2)
		}
		dir = file
		if (!sub("/[^/]*$", "", dir)) dir = "."
		print dir
	}
' "$profile" | sort -u > "$tmp/measured_dirs"

# Every line in the profile that opens a block, as line<TAB>file. The file is
# last for the same reason as in the zero-block table. A marker on the line
# ABOVE a block is only that block's when no other block opens there — a nested
# `if`, an `else` on the following line, or a second statement in a one-line
# body all put another block's opening line directly above this one, and reading
# a marker across that boundary waives a block nobody exempted and nobody wrote
# a reason for.
awk -v module="$module" -v OFS="$tab" '
	NR == 1 && /^mode:/ { next }
	!match($0, /[ \t]+[0-9]+[ \t]+[0-9]+$/) { next }
	{
		key = substr($0, 1, RSTART - 1)
		pos = match(key, /:[0-9]+\.[0-9]+,[0-9]+\.[0-9]+$/)
		if (pos == 0) next
		file = substr(key, 1, pos - 1)
		if (module != "" && substr(file, 1, length(module) + 1) == module "/") {
			file = substr(file, length(module) + 2)
		}
		span = substr(key, pos + 1)
		split(span, ends, ",")
		split(ends[1], a, ".")
		print a[1] + 0, file
	}
' "$profile" | sort -u > "$tmp/block_starts"

# Implementation files only. A branch that changes a test file has not created
# an obligation for some block elsewhere to be covered, and test files never
# appear in a coverage profile in the first place.
#
# Parse the rename pairs as well as the paths. They matter below: diffing only
# the destination path of a rename shows that path as a new file, which makes
# every line in it "changed" even when the move changed nothing. Passing both
# sides of the rename to git lets its rename detection produce the real content
# diff instead. `-M` is explicit so a caller's diff.renames=false cannot turn
# the gate back into the whole-file version.
: > "$tmp/changed"
: > "$tmp/renamed"
if ! diff_name_status "$repo_root" "$merge_base" HEAD "$tmp/name-status"; then
	echo "coverage-blocks: ERROR — could not parse the NUL-terminated diff for $base."
	echo "  Without exact paths the gate cannot know which lines changed, so it fails closed."
	exit 1
fi
while IFS="$tab" read -r status_hex first_hex second_hex; do
	[ -n "$status_hex" ] || continue
	if diff_names_hex_has_byte "$first_hex$second_hex" 0a; then
		echo "coverage-blocks: ERROR — a changed path contains a newline."
		echo "  The gate's line-oriented internal tables cannot represent it losslessly,"
		echo "  so it fails closed rather than risking the wrong path."
		exit 1
	fi
	diff_names_hex_decode "$status_hex" || {
		echo "coverage-blocks: ERROR — malformed encoded diff status."
		exit 1
	}
	status=$diff_names_decoded
	diff_names_hex_decode "$first_hex" || {
		echo "coverage-blocks: ERROR — malformed encoded diff path."
		exit 1
	}
	first=$diff_names_decoded
	second=""
	if [ -n "$second_hex" ]; then
		diff_names_hex_decode "$second_hex" || {
			echo "coverage-blocks: ERROR — malformed encoded rename destination."
			exit 1
		}
		second=$diff_names_decoded
	fi
	rename_from=""
	case $status in
	R*)
		f=$second
		rename_from=$first
		;;
	C*) f=$second ;;
	*) f=$first ;;
	esac
	case $f in
	*_test.go) ;;
	*.go)
		printf '%s\n' "$f" >> "$tmp/changed"
		[ -z "$rename_from" ] || printf '%s%s%s\n' "$second_hex" "$tab" "$first_hex" >> "$tmp/renamed"
		;;
	esac
done < "$tmp/name-status"

if [ ! -s "$tmp/changed" ]; then
	echo "coverage-blocks: no Go implementation changed against $base — nothing to check."
	exit 0
fi

rename_source() {
	diff_names_hex_encode "$1"
	rs_hex=$(awk -F"$tab" -v file="$diff_names_encoded" '$1 == file { print $2; exit }' "$tmp/renamed")
	[ -n "$rs_hex" ] || return 0
	diff_names_hex_decode "$rs_hex"
	printf '%s' "$diff_names_decoded"
}

# touched_lines <file> — the line numbers this branch added or modified, against
# the file as it stands now. -U0 keeps the hunk headers exact so no untouched
# neighbour is swept in. Same helper, same reasoning, as scripts/efficacy.sh.
#
# `-C "$repo_root"` is load-bearing, not tidiness. `git diff --name-only` prints
# repository-relative paths wherever it runs, but a pathspec is resolved against
# the caller's cwd — so from a subdirectory every pathspec would miss, every
# file's touched-line set would come back empty, and the gate would report
# "nothing to report" having measured nothing. Nothing in this script's usage
# says it must run from the repository root, and `repo_root` above exists
# precisely so it does not have to.
touched_lines() {
	file=$1
	rename_from=${2:-}
	if [ -n "$rename_from" ]; then
		diff_output=$(git -C "$repo_root" diff -M -U0 "$merge_base" HEAD -- "$rename_from" "$file")
	else
		diff_output=$(git -C "$repo_root" diff -M -U0 "$merge_base" HEAD -- "$file")
	fi
	printf '%s\n' "$diff_output" |
		awk '
			/^@@/ {
				plus = $3
				sub(/^\+/, "", plus)
				n = split(plus, parts, ",")
				start = parts[1] + 0
				count = (n > 1) ? parts[2] + 0 : 1
				for (i = 0; i < count; i++) print start + i
			}
		'
}

: > "$tmp/findings"
: > "$tmp/exempt"
: > "$tmp/unmeasured"
: > "$tmp/measured_changed"
bare_marker=0

while IFS= read -r f; do
	[ -n "$f" ] || continue
	dir=$(dirname "$f")
	if ! grep -qx -- "$dir" "$tmp/measured_dirs"; then
		printf '%s\n' "$f" >> "$tmp/unmeasured"
		continue
	fi
	printf '%s\n' "$f" >> "$tmp/measured_changed"

	WANT="$f" awk -F"$tab" '
		BEGIN { want = ENVIRON["WANT"] }
		function tailfile(  out, i) { out = $4; for (i = 5; i <= NF; i++) out = out "\t" $i; return out }
		tailfile() == want
	' "$tmp/zero" > "$tmp/blocks" || true
	[ -s "$tmp/blocks" ] || continue

	touched_lines "$f" "$(rename_source "$f")" > "$tmp/touched"
	[ -s "$tmp/touched" ] || continue

	# A block is in scope when ANY line this branch touched falls inside it —
	# not only when its opening line did. Editing the body of an error path
	# that no test enters is the same finding as adding one.
	awk -F"$tab" '
		NR == FNR { touched[$1 + 0] = 1; next }
		{
			for (l = $1 + 0; l <= $2 + 0; l++) {
				if (l in touched) { print; next }
			}
		}
	' "$tmp/touched" "$tmp/blocks" >> "$tmp/findings"
done < "$tmp/changed"

unmeasured_note() {
	[ -s "$tmp/unmeasured" ] || return 0
	echo
	echo "  Not measured — these changed files are in packages the coverage profile"
	echo "  does not cover, so this gate says nothing about them:"
	sed 's/^/    /' "$tmp/unmeasured"
	echo
	echo "  What is excluded, and why, is recorded in coverage_scope_test.go (ungatedPackages) and the Makefile."
}

if [ ! -s "$tmp/findings" ]; then
	if [ -s "$tmp/measured_changed" ]; then
		echo "coverage-blocks: nothing to report — every measured block on a line this branch changed was executed."
	else
		echo "coverage-blocks: nothing measured — no changed file is in a package the coverage profile covers."
	fi
	unmeasured_note
	exit 0
fi

# The narrow escape hatch. A reason is required: the Makefile's own coverage
# exclusion list carries the same rule ("do not add an exclusion without a
# reason recorded there"), and an exemption nobody has to justify is how an
# allowlist turns into a place gaps go to be forgotten.
: > "$tmp/kept"
while IFS="$tab" read -r start end stmts file; do
	src="$repo_root/$file"
	marker=""
	if [ -f "$src" ]; then
		marker=$(sed -n "${start}p" "$src" 2> /dev/null)
		above=$((start - 1))
		above_key=$(printf '%s%s%s' "$above" "$tab" "$file")
		if [ "$above" -ge 1 ] && ! grep -qxF -- "$above_key" "$tmp/block_starts"; then
			marker="$marker
$(sed -n "${above}p" "$src" 2> /dev/null)"
		fi
	fi
	case "$marker" in
	*//coverage:exempt*)
		if printf '%s\n' "$marker" | grep -Eq '//coverage:exempt[[:space:]]+[^[:space:]]'; then
			printf '%s%s%s%s%s%s%s\n' "$start" "$tab" "$end" "$tab" "$stmts" "$tab" "$file" >> "$tmp/exempt"
			continue
		fi
		bare_marker=1
		;;
	esac
	printf '%s%s%s%s%s%s%s\n' "$start" "$tab" "$end" "$tab" "$stmts" "$tab" "$file" >> "$tmp/kept"
done < "$tmp/findings"

exempt_count=$(wc -l < "$tmp/exempt" | tr -d ' ')
kept_count=$(wc -l < "$tmp/kept" | tr -d ' ')

exempt_note=""
[ "$exempt_count" -gt 0 ] && exempt_note=" ($exempt_count exempt)"

# Which blocks were waived, not just how many. A count alone puts the reviewer
# in the position of re-deriving the mapping from the diff, which is where an
# exemption stops being reviewable.
exempt_list() {
	[ -s "$tmp/exempt" ] || return 0
	echo
	echo "  Exempt by //coverage:exempt:"
	awk -F"$tab" '
		function tailfile(  out, i) { out = $4; for (i = 5; i <= NF; i++) out = out "\t" $i; return out }
		{ printf "    %s:%s-%s\n", tailfile(), $1, $2 }
	' "$tmp/exempt"
}

# The branch-wide hatch, applied last so its output still says what it waved
# through. Matches EFFICACY_EXEMPT / the efficacy-exempt label: visible on the
# pull request, not buried in a tracked config file.
if [ "${COVERAGE_BLOCKS_EXEMPT:-0}" = "1" ]; then
	echo "coverage-blocks: exempt — COVERAGE_BLOCKS_EXEMPT=1 waived $kept_count finding(s)$exempt_note."
	echo "  Say why in the pull request description."
	exit 0
fi

if [ "$kept_count" -eq 0 ]; then
	echo "coverage-blocks: nothing to report — every measured block on a line this branch changed was executed$exempt_note."
	exempt_list
	unmeasured_note
	exit 0
fi

echo "coverage-blocks: $kept_count block(s) this branch changed never executed$exempt_note."
exempt_list
unmeasured_note
echo
awk -F"$tab" '
	function tailfile(  out, i) { out = $4; for (i = 5; i <= NF; i++) out = out "\t" $i; return out }
	{ printf "  %s:%s-%s  %s stmt(s)\n", tailfile(), $1, $2, $3 }
' "$tmp/kept"
echo
echo "  Each of these is a block the test suite never entered, on a line this"
echo "  branch changed. Cover it, or mark it with a reason:"
echo
echo "    //coverage:exempt <why this block cannot be covered>"
echo
echo "  on the block's opening line or the line directly above it."
if [ "$bare_marker" -eq 1 ]; then
	echo
	echo "  NOTE: a //coverage:exempt marker with no reason after it was found and"
	echo "  ignored. The marker needs a reason to count."
fi
exit 1
