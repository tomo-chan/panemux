# Shared NUL-safe `git diff --name-status` parsing for the diff-scoped gates.
# This file is sourced by POSIX sh scripts; it is not meant to be executed.
#
# Git's line-oriented --name-status output is not a lossless representation of
# every valid filename: unless -z is used, tabs, newlines and non-ASCII bytes
# are C-quoted, and the quoted spelling is not the path on disk. Shell variables
# cannot carry NUL bytes either, so the parser below hex-encodes every NUL-
# separated token before it enters line-oriented shell/awk processing. Callers
# decode a token only at the point where they hand it to git or the filesystem.
# The encoded form is also what the callers store when a tab-separated internal
# table needs a path in a non-final field.

# diff_names_hex_encode <string> — encode the argument as lowercase hex in
# $diff_names_encoded. The argument is written to od through a pipe rather than
# expanded into printf output, so tabs, newlines and non-ASCII bytes survive
# exactly.
diff_names_hex_encode() {
	diff_names_encoded=$(printf '%s' "$1" | od -An -v -tx1 | tr -d ' \n')
}

# diff_names_hex_decode <hex> — decode into $diff_names_decoded. The decoder
# turns each byte into a three-digit octal printf escape; it never interpolates
# the input as a printf format itself. A sentinel preserves trailing newlines,
# which command substitution would otherwise strip.
diff_names_hex_decode() {
	diff_names_decoded=""
	[ -n "$1" ] || return 0
	if ! diff_names_format=$(printf '%s\n' "$1" | awk '
		function value(c) { return index("0123456789abcdef", c) - 1 }
		length($0) % 2 != 0 || $0 ~ /[^0-9a-f]/ { exit 1 }
		{
			for (i = 1; i <= length($0); i += 2) {
				byte = value(substr($0, i, 1)) * 16 + value(substr($0, i + 1, 1))
				printf "\\%03o", byte
			}
		}
	'); then
		return 1
	fi
	diff_names_decoded=$(printf "$diff_names_format"; printf x)
	diff_names_decoded=${diff_names_decoded%x}
}

# diff_names_hex_has_byte <hex> <two-lowercase-hex-digits> — true when the
# encoded byte sequence contains that byte. Pair-aware, so the two characters
# cannot match across a byte boundary.
diff_names_hex_has_byte() {
	printf '%s\n' "$1" | awk -v want="$2" '
		{
			found = 0
			for (i = 1; i <= length($0); i += 2) {
				if (substr($0, i, 2) == want) found = 1
			}
		}
		END { exit(found ? 0 : 1) }
	'
}

# diff_name_status <repo> <merge-base> <end> <output> — write the diff's
# name-status records as:
#
#   hex(status) TAB hex(first-path) [TAB hex(second-path)]
#
# Rename and copy records carry both paths. Every other status carries one.
# The output is line-oriented because hex bytes cannot themselves contain a
# newline or tab. The input remains NUL-terminated end to end: git writes it
# to a temporary file, xargs passes each NUL-separated token as one argument,
# and od encodes that argument without the shell ever treating it as text
# split on whitespace.
diff_name_status() {
	dns_repo=$1
	dns_base=$2
	dns_end=$3
	dns_out=$4

	dns_raw=$(mktemp "${TMPDIR:-/tmp}/panemux-diff-names.XXXXXX") || return 1
	if ! git -C "$dns_repo" diff -M --name-status -z "$dns_base" "$dns_end" > "$dns_raw"; then
		rm -f "$dns_raw"
		return 1
	fi

	# -0 is not POSIX, but it is the portable intersection of the BSD and GNU
	# xargs versions this repository's macOS/Linux developers and CI use. Check
	# it explicitly: an xargs without it would otherwise produce an empty token
	# stream, which is indistinguishable from an empty diff.
	if ! printf '' | xargs -0 true > /dev/null 2>&1; then
		rm -f "$dns_raw"
		return 1
	fi

	< "$dns_raw" xargs -0 sh -c '
		for token do
			printf "%s" "$token" | od -An -v -tx1 | tr -d " \\n"
			printf "\n"
		done
	' sh | awk '
		BEGIN { OFS = "\t"; state = 0; bad = 0 }
		function badhex(s) { return length(s) % 2 != 0 || s ~ /[^0-9a-f]/ }
		state == 0 {
			status = $0
			if (status == "" || badhex(status)) bad = 1
			prefix = substr(status, 1, 2)
			# R is 0x52 and C is 0x43. Those are the only two-path statuses.
			if (prefix == "52" || prefix == "43") state = 2
			else state = 1
			next
		}
		state == 1 {
			if ($0 == "" || badhex($0)) bad = 1
			print status, $0
			state = 0
			next
		}
		state == 2 {
			if ($0 == "" || badhex($0)) bad = 1
			first = $0
			state = 3
			next
		}
		state == 3 {
			if ($0 == "" || badhex($0)) bad = 1
			print status, first, $0
			state = 0
			next
		}
		END {
			if (state != 0) bad = 1
			exit(bad ? 1 : 0)
		}
	' > "$dns_out"
	dns_rc=$?
	rm -f "$dns_raw"
	return "$dns_rc"
}
