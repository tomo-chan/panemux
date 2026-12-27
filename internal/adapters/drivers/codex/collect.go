package codex

import (
	"encoding/json"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	domainagent "panemux/internal/domain/agent"
	"panemux/internal/ports"
)

// Codex tasks (issue #264). Codex writes no file that says which process
// runs which session, or in what state: a codex process's session is the
// rollout (~/.codex/sessions/YYYY/MM/DD/rollout-<time>-<session ID>.jsonl) it
// holds open, and its state is the newest turn of that session — from
// ~/.codex/thread_history_1.sqlite's thread_turns (codex-cli 0.157 and
// later), or else from the last turn event in the rollout — taken together
// with the process being alive. Checked on real codex-cli 0.142.2 and 0.157.1
// (macOS) and 0.157.1 (Linux); see docs/backend/tasks/collection.md.

// Driver is Codex's collect adapter. Its live sections are the
// rollouts codex processes hold open and the approval requests its
// PermissionRequest hook recorded (issue #384), and its stopped section the
// rollouts under ~/.codex/sessions (issue #264).

// Codex's sections, within the "codex" namespace.
const (
	codexSectionOpen       = "open"
	codexSectionPermission = "permission"
	codexSectionRollouts   = "rollouts"
)

// codexProgram is the base name of codex's executable, which the open
// section looks for among the processes.
const codexProgram = AgentID

func (Driver) Sections() []ports.CollectSection {
	return []ports.CollectSection{
		{Name: codexSectionOpen, Stage: ports.StageLive, Script: codexOpenScript},
		{Name: codexSectionPermission, Stage: ports.StageLive, Script: codexPermissionScript},
		{Name: codexSectionRollouts, Stage: ports.StageStopped, Script: codexRolloutsScript},
	}
}

func (Driver) ProcessHints() []string { return []string{codexProgram} }

func (Driver) NewCollection() ports.AgentCollection { return &Collected{} }

func (Driver) StateNote(input ports.StateNoteInput) string {
	if input.Location.Kind == ports.LocationDaemon {
		return "This session runs in codex's shared daemon: codex was started without --no-daemon, and nothing on " +
			"the host says which pane shows it. The dashboard's own starts use --no-daemon."
	}
	switch input.State {
	case domainagent.StateRun:
		return "Codex has no session of its own yet: it is waiting for its first instruction, held at a start-up " +
			"screen (trusting the directory, a new model, a usage limit), or running its session in codex's shared " +
			"daemon, which the dashboard lists as a task of its own. Open the pane to see which. Done and labels " +
			"become available on the session."
	case domainagent.StateBusy:
		return "Unless codex's permission hook is registered on this host, a command waiting for approval also " +
			"shows as working."
	case domainagent.StateUnknown:
		return "Neither codex's thread history nor the end of its session log says whether a turn is in progress."
	}
	return ""
}

// codexOpenScript lists the open rollouts. Codex writes no file that ties a process to its session (issue #264): the
// rollout a codex process holds open is its session, found through
// /proc/<pid>/fd, or lsof where there is no /proc. Each codex process gets a
// "<pid>\t<etime>" row, then one row per rollout it holds open:
//
//	<pid>\t<etime>\t<mtime> <size>\t<status> <started_at>\t<turn event line>\t<response item line>\t<"cwd":"...">
//	\t<"originator":"...">\t<path>        (one line)
//
// where etime is how long the process has run (ps's [[dd-]hh:]mm:ss), status
// and started_at are the session's newest thread_turns row in
// ~/.codex/thread_history_1.sqlite when sqlite3 can read one, and the two
// lines are the first 512 bytes of the last turn event (task_started,
// task_complete, turn_aborted) and the last response item in the rollout's
// final MiB — every task_* or turn_* event but turn_diff, so one this build
// does not know is handed over rather than passed by. Only a session ID made of hex digits and dashes — the shape of
// the UUID in the file name — is put into the query.
const codexOpenScriptTemplate = `db="$HOME/.codex/thread_history_1.sqlite"
tab=$(printf '\t')
process_rows=$(ps -U "$uid" -o pid=,etime=,command= 2>/dev/null)
if [ "$use_proc_exe" = yes ]; then
	exe_rows=$(ps -U "$uid" -o pid=,exe= 2>/dev/null)
else
	exe_rows=$(ps -U "$uid" -o pid=,comm= 2>/dev/null)
fi
if [ -n "$exe_rows" ]; then
	exe_probe_rows=$(printf '%s\n' "$exe_rows" | awk -v exact="$use_proc_exe" '{
		pid = $1
		line = $0
		sub(/^[ ]*[0-9]+[ ]+/, "", line)
		if (exact == "yes" && line ~ /\?/) print "Q\t" pid; else print "E\t" pid "\t" line
	}')
	if [ "$use_proc_exe" = yes ]; then
		questioned_exes=$(printf '%s\n' "$exe_probe_rows" | awk -F '\t' '$1 == "Q" { print $2 }')
		if [ -n "$questioned_exes" ]; then
			exact_exes=$(printf '%s\n' "$questioned_exes" |
			while read -r pid; do
				x=$(exe "$pid" 2>/dev/null)
				printf 'E\t%s\t%s\n' "$pid" "$x"
			done)
			exe_probe_rows="$exe_probe_rows
$exact_exes"
		fi
	fi
else
	exe_probe_rows=$(printf '%s\n' "$process_rows" |
	while read -r pid et cmd; do
		x=$(exe "$pid" 2>/dev/null)
		printf 'E\t%s\t%s\n' "$pid" "$x"
	done)
fi
codex_procs=$(
	{
		printf '%s\n' "$process_rows" | awk '{
			pid = $1
			et = $2
			line = $0
			sub(/^[ ]*[0-9]+[ ]+[^ ]+[ ]+/, "", line)
			print "C\t" pid "\t" et "\t" line
		}'
		printf '%s\n' "$exe_probe_rows"
	} | awk -F '\t' '
	$1 == "C" {
		n++
		cpid[n] = $2
		etime[n] = $3
		cmd[n] = $4
		next
	}
	$1 == "E" { exe[$2] = $3; next }
	END {
		for (i = 1; i <= n; i++) {
			x = exe[cpid[i]]
			if (x == "-" || x == "" || x ~ /[[:cntrl:]]/) {
				x = cmd[i]
				sub(/[ \t].*$/, "", x)
			}
			sub(/ \(deleted\)$/, "", x)
			base = x
			sub(/.*\//, "", base)
			if (base == "__PANEMUX_CODEX_PROGRAM__") printf "%s\t%s\n", cpid[i], etime[i]
		}
	}'
)
if [ -n "$codex_procs" ]; then
	printf '%s\n' "$codex_procs"
	rollout_rows=$(
		if [ "$(uname -s 2>/dev/null)" != Darwin ] && [ -d /proc/$$/fd ]; then
			fd_rows=
			fd_count=0
			set --
			while read -r pid et; do
				for fd in "/proc/$pid/fd"/*; do
					[ -L "$fd" ] || continue
					fd_count=$((fd_count + 1))
					row="D${tab}${fd_count}${tab}${pid}${tab}${et}${tab}${fd}"
					if [ -z "$fd_rows" ]; then
						fd_rows=$row
					else
						fd_rows="$fd_rows
$row"
					fi
					set -- "$@" "$fd"
				done
			done <<-EOF
			$codex_procs
			EOF
			emit_fd_rows_exact() {
				printf '%s\n' "$fd_rows" |
				while IFS="$tab" read -r marker n pid et fd; do
					[ "$marker" = D ] || continue
					p=$(readlink "$fd" 2>/dev/null) || continue
					p=$(exe_value_safe "$p") || continue
					base=${p##*/}
					if [ "${base#rollout-}" != "$base" ] && [ "${base%.jsonl}" != "$base" ]; then
						printf '%s\t%s\t%s\n' "$pid" "$et" "$p"
					fi
				done
			}
			batch_readlink=no
			probe_hex=$(readlink -z "/proc/$$/exe" "/proc/$$/exe" 2>/dev/null |
				od -An -v -tx1 2>/dev/null)
			probe_nuls=0
			for probe_byte in $probe_hex; do
				[ "$probe_byte" = 00 ] && probe_nuls=$((probe_nuls + 1))
			done
			[ "$probe_nuls" -eq 2 ] && batch_readlink=yes
			if [ "$batch_readlink" = yes ] && [ "$fd_count" -gt 0 ]; then
				fd_targets_hex=$(readlink -z "$@" 2>/dev/null | od -An -v -tx1 2>/dev/null)
				fd_target_rows=$({
					printf '%s\n' "$fd_rows"
					printf '%s\n' Z
					printf '%s\n' "$fd_targets_hex"
				} | awk -v want="$fd_count" '
					BEGIN { hexchars = "0123456789abcdef" }
					function hexbyte(h,   c) {
						c = tolower(h)
						return (index(hexchars, substr(c, 1, 1)) - 1) * 16 + index(hexchars, substr(c, 2, 1)) - 1
					}
					function encodedbyte(byte) {
						if (byte == 37 || byte == 92 || byte >= 128) return sprintf("\\0%03o", byte)
						return sprintf("%c", byte)
					}
					/^D\t/ {
						n++
						split($0, a, "\t")
						pid[n] = a[3]
						etime[n] = a[4]
						next
					}
					$0 == "Z" { hex = 1; next }
					hex {
						for (field = 1; field <= NF; field++) {
							byte = hexbyte($field)
							if (byte == 0) {
								target[++nt] = cur
								bad[nt] = ctrl
								cur = ""
								ctrl = 0
							} else {
								if (byte < 32 || byte == 127) ctrl = 1
								else cur = cur encodedbyte(byte)
							}
						}
					}
					END {
						printf "B\t%s\n", nt == want ? "yes" : "no"
						if (nt == want) {
							for (i = 1; i <= nt; i++) {
								if (bad[i]) continue
								p = target[i]
								base = p
								sub(/.*\//, "", base)
								if (base ~ /^rollout-/ && base ~ /\.jsonl$/) printf "X\t%s\t%s\t%s\n", pid[i], etime[i], p
							}
						}
					}
				')
				batch_ok=no
				resolved_rows=
				while IFS="$tab" read -r marker first second encoded; do
					if [ "$marker" = B ]; then
						batch_ok=$first
					elif [ "$marker" = X ]; then
						p=$(printf '%b' "$encoded")
						row="$first${tab}$second${tab}$p"
						if [ -z "$resolved_rows" ]; then
							resolved_rows=$row
						else
							resolved_rows="$resolved_rows
$row"
						fi
					fi
				done <<-EOF
				$fd_target_rows
				EOF
				if [ "$batch_ok" = yes ]; then
					[ -z "$resolved_rows" ] || printf '%s\n' "$resolved_rows"
				else
					emit_fd_rows_exact
				fi
			else
				emit_fd_rows_exact
			fi
		else
			codex_pids=$(printf '%s\n' "$codex_procs" |
				awk '$1 ~ /^[0-9]+$/ { if (s != "") s = s ","; s = s $1 } END { print s }')
			if [ -n "$codex_pids" ]; then
				{
					printf '%s\n' "$codex_procs" | awk '{ printf "E\t%s\t%s\n", $1, $2 }'
					lsof -n -P -p "$codex_pids" -Fpn 2>/dev/null | lsof_names_without_controls
				} | awk '
					/^E\t/ {
						n = split($0, a, "\t")
						if (n >= 3) et[a[2]] = a[3]
						next
					}
					/^p[0-9]+$/ { pid = substr($0, 2); next }
					/^n/ && pid != "" && (pid in et) {
						p = substr($0, 2)
						base = p
						sub(/.*\//, "", base)
						if (base ~ /^rollout-.*\.jsonl$/) printf "%s\t%s\t%s\n", pid, et[pid], p
					}'
			fi
		fi
	)
	if [ -n "$rollout_rows" ]; then
		printf '%s\n' "$rollout_rows" | {
			seq=0
			input_rows=
			ids=
			while IFS="$tab" read -r pid et p; do
				seq=$((seq + 1))
				id=${p##*/}
				id=${id%.jsonl}
				id=${id#rollout-????-??-??T??-??-??-}
				case $id in *[!0-9a-f-]*|'') id= ;; esac
				row="R${tab}${seq}${tab}${pid}${tab}${et}${tab}${id}${tab}${p}"
				if [ -z "$input_rows" ]; then
					input_rows=$row
				else
					input_rows="$input_rows
$row"
				fi
				if [ -n "$id" ]; then
					if [ -z "$ids" ]; then ids="'$id'"; else ids="$ids,'$id'"; fi
				fi
				set -- "$@" "$p"
			done
			stat_rows=
			status_rows=
			scan_input_rows=
			scan_rows=
			head_rows=
			scan_diagnostic_rows=
			if [ "$seq" -gt 0 ]; then
				stat_rows=$(mtime_batch "$@" 2>/dev/null | awk -F '\t' 'NF >= 2 { print "M\t" $2 "\t" $1 }')
				if [ -n "$stat_rows" ]; then
					scan_input_rows=$({
						[ -n "$input_rows" ] && printf '%s\n' "$input_rows"
						printf '%s\n' "$stat_rows"
					} | awk -F '\t' '
						function joinfields(start, n, a,   i, out) {
							out = a[start]
							for (i = start + 1; i <= n; i++) out = out "\t" a[i]
							return out
						}
						/^R\t/ {
							n = split(substr($0, 3), a, "\t")
							if (n >= 5) {
								order[++nr] = a[1]
								path[a[1]] = joinfields(5, n, a)
							}
							next
						}
						/^M\t/ { exists[$2] = 1; next }
						END {
							for (i = 1; i <= nr; i++) {
								seq = order[i]
								if (path[seq] in exists) {
									ord++
									printf "F\t%d\t%s\t%s\n", ord, seq, path[seq]
								}
							}
						}
					')
				fi
				set --
				scan_count=0
				if [ -n "$scan_input_rows" ]; then
					while IFS="$tab" read -r marker ord scan_seq p; do
						[ "$marker" = F ] || continue
						scan_count=$((scan_count + 1))
						set -- "$@" "$p" /dev/null
					done <<-EOF
					$scan_input_rows
					EOF
				fi
				if [ -n "$ids" ] && [ -f "$db" ]; then
					q="select x.thread_id || char(9) || x.status || ' ' || coalesce(x.started_at, '')"
					q="$q from thread_turns x where x.thread_id in ($ids)"
					q="$q and x.rowid = (select y.rowid from thread_turns y where y.thread_id = x.thread_id"
					q="$q order by y.rollout_ordinal desc limit 1)"
					status_rows=$(sqlite3 -readonly "$db" "$q" </dev/null 2>/dev/null |
						awk 'index($0, "\t") > 0 { print "S\t" $0 }')
				fi
				if [ "$scan_count" -gt 0 ]; then
					scan_rows=$(POSIXLY_CORRECT=1 tail -c 1048576 "$@" 2>/dev/null | awk -v count="$scan_count" '
						BEGIN { ord = 1 }
						function flushrow() {
							if (ord >= 1 && ord <= count) {
								events[ord] = ev
								responses[ord] = ri
							}
						}
						/^==> / && substr($0, length($0) - 3) == " <==" {
							if ($0 == "==> /dev/null <==") {
								flushrow()
								ord++
								ev = ""
								ri = ""
								infile = 0
							} else {
								infile = 1
							}
							next
						}
						infile && ord >= 1 && ord <= count {
							if ($0 ~ /"payload":[{]"type":"(task|turn)_[a-z_]*"/ &&
								$0 !~ /"payload":[{]"type":"__PANEMUX_CODEX_EVENT_DIFF__"/) ev = substr($0, 1, 512)
							if ($0 ~ /"type":"response_item"/) ri = substr($0, 1, 512)
						}
						END {
							if (ord == count + 1) {
								for (i = 1; i <= count; i++) printf "T\t%d\t%s\t%s\n", i, events[i], responses[i]
							}
						}
					')
					head_rows=$(POSIXLY_CORRECT=1 head -n 1 "$@" 2>/dev/null | awk -v count="$scan_count" '
						BEGIN { ord = 1 }
						function flushrow() {
							if (ord >= 1 && ord <= count) {
								cwds[ord] = cwd
								origins[ord] = origin
							}
						}
						/^==> / && substr($0, length($0) - 3) == " <==" {
							if ($0 == "==> /dev/null <==") {
								flushrow()
								ord++
								cwd = ""
								origin = ""
								have = 0
								infile = 0
							} else {
								infile = 1
							}
							next
						}
						infile && ord >= 1 && ord <= count && !have {
							have = 1
							if (match($0, /"cwd":"[^"]*"/)) cwd = substr($0, RSTART, RLENGTH)
							if (match($0, /"originator":"[^"]*"/)) origin = substr($0, RSTART, RLENGTH)
						}
						END {
							if (ord == count + 1) {
								for (i = 1; i <= count; i++) printf "H\t%d\t%s\t%s\n", i, cwds[i], origins[i]
							}
						}
					')
					if [ -z "$scan_rows" ] || [ -z "$head_rows" ]; then
						scan_diagnostic_rows="X${tab}scan-metadata-withheld${tab}${scan_count}"
					fi
				fi
			fi
			{
				[ -n "$scan_diagnostic_rows" ] && printf '%s\n' "$scan_diagnostic_rows"
				[ -n "$input_rows" ] && printf '%s\n' "$input_rows"
				[ -n "$stat_rows" ] && printf '%s\n' "$stat_rows"
				[ -n "$status_rows" ] && printf '%s\n' "$status_rows"
				[ -n "$scan_input_rows" ] && printf '%s\n' "$scan_input_rows"
				[ -n "$scan_rows" ] && printf '%s\n' "$scan_rows"
				[ -n "$head_rows" ] && printf '%s\n' "$head_rows"
			} | awk '
				/^X\tscan-metadata-withheld\t/ { print; next }
				function joinfields(start, n, a,   i, out) {
					out = a[start]
					for (i = start + 1; i <= n; i++) out = out "\t" a[i]
					return out
				}
				/^R\t/ {
					n = split(substr($0, 3), a, "\t")
					if (n >= 5) {
						seq = a[1]
						order[++nr] = seq
						pid[seq] = a[2]
						etime[seq] = a[3]
						id[seq] = a[4]
						path[seq] = joinfields(5, n, a)
					}
					next
				}
				/^M\t/ {
					rest = substr($0, 3)
					pos = index(rest, "\t")
					if (pos > 0) mtime[substr(rest, 1, pos - 1)] = substr(rest, pos + 1)
					next
				}
				/^S\t/ {
					rest = substr($0, 3)
					pos = index(rest, "\t")
					if (pos > 0) status[substr(rest, 1, pos - 1)] = substr(rest, pos + 1)
					next
				}
				/^F\t/ {
					n = split(substr($0, 3), a, "\t")
					if (n >= 2) scanord[a[2]] = a[1]
					next
				}
				/^T\t/ {
					n = split(substr($0, 3), a, "\t")
					if (n >= 3) {
						event[a[1]] = a[2]
						response[a[1]] = joinfields(3, n, a)
					}
					next
				}
				/^H\t/ {
					n = split(substr($0, 3), a, "\t")
					if (n >= 3) {
						cwd[a[1]] = a[2]
						origin[a[1]] = joinfields(3, n, a)
					}
					next
				}
				END {
					for (i = 1; i <= nr; i++) {
						seq = order[i]
						p = path[seq]
						if ((p in mtime) && p != "") {
							scan = scanord[seq]
							printf "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", \
								pid[seq], etime[seq], mtime[p], status[id[seq]], \
								event[scan] "\t" response[scan], cwd[scan], origin[scan], p
						}
					}
				}'
		}
	fi
fi
`

var codexOpenScript = strings.NewReplacer(
	"__PANEMUX_CODEX_PROGRAM__", codexProgram,
	"__PANEMUX_CODEX_EVENT_DIFF__", codexEventDiff,
).Replace(codexOpenScriptTemplate)

// codexPermissionScript prints "<session ID> <turn ID> <unix seconds>" for
// each approval request codex_permission_hook.sh, a PermissionRequest hook
// the user registers, recorded under ~/.local/state/panemux/codex-permission/
// (issue #384): one file per session, the session's latest request, one line
// each. The hook removes records older than 7 days, so they are read with a
// single cat; a host without the hook prints the heading and no rows.
const codexPermissionScript = `cat "$HOME"/.local/state/panemux/codex-permission/* 2>/dev/null
`

// codexRolloutsScript prints
// "<mtime>\t<size>\t<file name>\t<"cwd":"...">\t<"originator":"...">\t<"cli_version":"...">"
// of its first line for the rollouts (~/.codex/sessions/YYYY/MM/DD/rollout-*.jsonl)
// modified in the last 7 days, newest first, counting only the TUI's
// (originator "codex-tui"): the 100 are taken after that filter, so a host
// where codex exec writes many rollouts does not push the TUI's sessions out.
const codexRolloutsScript = `find "$HOME/.codex/sessions" -mindepth 4 -maxdepth 4 \
	-type f -name 'rollout-*.jsonl' -mtime -7 2>/dev/null |
while IFS= read -r p; do
	t=$(mtime "$p" 2>/dev/null) && echo "$t $p"
done | sort -k1,1nr -k2,2nr -k3r | while read -r t s p; do
	l=$(head -n 1 "$p" 2>/dev/null)
	o=$(printf '%s\n' "$l" | grep -o '"originator":"[^"]*"' | head -n 1)
	[ "$o" = '"originator":"codex-tui"' ] || continue
	c=$(printf '%s\n' "$l" | grep -o '"cwd":"[^"]*"' | head -n 1)
	v=$(printf '%s\n' "$l" | grep -o '"cli_version":"[^"]*"' | head -n 1)
	printf '%s\t%s\t%s\t%s\t%s\t%s\n' "$t" "$s" "${p##*/}" "$c" "$o" "$v"
done | head -n 100
`

// Collected is Codex's part of one host's output.
type Collected struct {
	// Ages is how long each codex process has run, in seconds.
	Ages map[int]int64
	// Permissions is each session's latest approval request (issue #384),
	// by session ID.
	Permissions map[string]Permission
	// malformed counts the codex/open and codex/rollouts rows that could
	// not be read, each distinct row (malformedRows) once: a rollout open
	// on two descriptors is listed twice. unreadable are the processes one
	// of whose codex/open rows could not be read.
	malformedRows map[string]bool
	unreadable    map[int]bool
	// scanMetadataWithheldCount is how many rollout scan inputs were involved
	// when inconsistent scan framing made the script withhold their metadata.
	scanMetadataWithheldCount int
	// Open is every rollout a codex process holds open, and Rollouts the
	// rollouts under ~/.codex/sessions.
	Open                 []OpenRollout
	Rollouts             []Rollout
	malformed            []ports.FormatObservation
	scanMetadataWithheld bool
}

func (c *Collected) AddRow(section, line string) {
	switch section {
	case codexSectionOpen:
		if count, ok := parseCodexScanDiagnosticRow(line); ok {
			c.scanMetadataWithheld = true
			c.scanMetadataWithheldCount = count
		} else if pid, age, ok := parseCodexAgeRow(line); ok {
			if c.Ages == nil {
				c.Ages = map[int]int64{}
			}
			c.Ages[pid] = age
		} else if o, ok := parseCodexOpenRow(line); ok {
			c.Open = append(c.Open, o)
		} else if strings.Count(line, "\t") > 1 {
			// Not ps's "<pid>\t<etime>": a rollout row codex's files
			// could not be read into.
			c.addMalformed(section, line)
			// Only a listed codex process's PID is ever looked up here.
			if pid, err := strconv.Atoi(line[:strings.IndexByte(line, '\t')]); err == nil {
				if c.unreadable == nil {
					c.unreadable = map[int]bool{}
				}
				c.unreadable[pid] = true
			}
		}
	case codexSectionPermission:
		if sessionID, record, ok := parseCodexPermissionRow(line); ok {
			if c.Permissions == nil {
				c.Permissions = map[string]Permission{}
			}
			c.Permissions[sessionID] = record
		}
	case codexSectionRollouts:
		if r, ok := parseCodexRolloutRow(line); ok {
			c.Rollouts = append(c.Rollouts, r)
		} else if strings.TrimSpace(line) != "" {
			c.addMalformed(section, line)
		}
	}
}

// ScanMetadataWithheld reports whether inconsistent scan framing made the
// script withhold all rollout scan metadata, and how many scan inputs were
// involved. It carries no rollout path or content.
func (c *Collected) ScanMetadataWithheld() (int, bool) {
	if !c.scanMetadataWithheld {
		return 0, false
	}
	return c.scanMetadataWithheldCount, true
}

func (c *Collected) addMalformed(section, line string) {
	key := section + "\n" + line
	if c.malformedRows[key] {
		return
	}
	if c.malformedRows == nil {
		c.malformedRows = map[string]bool{}
	}
	c.malformedRows[key] = true
	c.malformed = append(c.malformed, ports.FormatObservation{
		Kind: ports.FormatMalformedRow, Example: AgentID + "/" + section + ": " + line,
	})
}

// AddFile is never called: no codex section declares files.
//
//coverage:exempt the parser calls AddFile only for a section that declares files, and none of codex's does
func (c *Collected) AddFile(string, string, []byte) {}

// Prepared orders the rollouts newest first, each open one carrying the
// file name it was found under.
func (c *Collected) Prepared() ports.AgentCollection {
	p := &Collected{
		Ages:                      c.Ages,
		Open:                      append([]OpenRollout(nil), c.Open...),
		Rollouts:                  append([]Rollout(nil), c.Rollouts...),
		Permissions:               c.Permissions,
		malformed:                 append([]ports.FormatObservation(nil), c.malformed...),
		unreadable:                c.unreadable,
		scanMetadataWithheld:      c.scanMetadataWithheld,
		scanMetadataWithheldCount: c.scanMetadataWithheldCount,
	}
	sort.SliceStable(p.Rollouts, func(i, j int) bool { return newerCodexRollout(p.Rollouts[i], p.Rollouts[j]) })
	for i := range p.Open {
		p.Open[i].Rollout.File = p.Open[i].File
	}
	sort.SliceStable(p.Open, func(i, j int) bool { return newerCodexRollout(p.Open[i].Rollout, p.Open[j].Rollout) })
	return p
}

// StoppedSessions are the interactive rollouts no live codex process
// holds open, newest first.
func (c *Collected) StoppedSessions(obs ports.HostObservation, _ []ports.Session) []ports.StoppedSession {
	held := c.heldSessions(obs)
	seen := map[string]bool{}
	var stopped []ports.StoppedSession
	for _, r := range c.Rollouts {
		if r.Originator != codexOriginatorTUI || held[r.SessionID] || seen[r.SessionID] {
			continue
		}
		seen[r.SessionID] = true
		stopped = append(stopped, ports.StoppedSession{
			SessionID: r.SessionID, CWD: r.CWD, ModTime: r.ModTime,
		})
	}
	return stopped
}

// LogVersionFor returns a stopped session's rollout version; a live session
// already carries the exact open rollout it was found from.
func (c *Collected) LogVersionFor(sessionID string, current *ports.LogVersion) *ports.LogVersion {
	if current != nil {
		return current
	}
	for _, r := range c.Rollouts {
		if r.SessionID == sessionID && r.Originator == codexOriginatorTUI {
			return codexLogVersion(r)
		}
	}
	return nil
}

// Rollout is one rollout the collection found: its session ID (from the
// file name), the cwd, originator and cli_version of its session_meta line,
// and the file's modification time and size. Version is recorded, never
// checked.
type Rollout struct {
	File       string
	SessionID  string
	CWD        string
	Originator string
	Version    string
	ModTime    int64
	Size       int64
}

// OpenRollout is a rollout a codex process holds open.
type OpenRollout struct {
	// File is the rollout's base name, which starts with its creation time.
	File    string
	Rollout Rollout
	Turn    Turn
	PID     int
	// Elapsed is how long the process has run, in seconds; -1 when ps did
	// not say.
	Elapsed int64
}

// Turn is what the collection read about a session's newest turn.
type Turn struct {
	// DBStatus and DBStartedAt are the newest thread_turns row (Unix
	// seconds), empty and 0 without one.
	DBStatus string
	// Event is the last task_started, task_complete or turn_aborted in the
	// rollout's tail, and EventAt its time (Unix milliseconds, 0 unknown).
	Event string
	// UnknownEvent is the last turn event of the tail instead, when it is
	// one this build does not know (a task_* or turn_* event other than
	// those and turn_diff).
	UnknownEvent string
	// LastItem is the payload type of the last response_item in the tail,
	// and LastItemName the name it calls, for a call.
	LastItem     string
	LastItemName string
	// TurnID is the turn Event started, when Event is task_started.
	TurnID      string
	DBStartedAt int64
	EventAt     int64
	// LastItemAt is the time the last response_item carries itself (Unix
	// milliseconds, 0 unknown).
	LastItemAt int64
}

// Permission is the approval request codex's PermissionRequest hook
// last recorded for a session (issue #384): its turn, and when (Unix
// milliseconds, on the host's clock).
type Permission struct {
	TurnID string
	At     int64
}

// codexOriginatorTUI is the session_meta originator of a session the TUI
// started, whether the TUI wrote the rollout itself (source "cli") or through
// codex's shared app-server daemon (source "vscode"). codex exec
// ("codex_exec") and the desktop app write rollouts too.
const codexOriginatorTUI = "codex-tui"

// What codex records about a turn: thread_turns statuses, rollout events,
// and the response item and tool that ask the person a question.
const (
	codexTurnInProgress  = "inProgress"
	codexTurnCompleted   = "completed"
	codexTurnInterrupted = "interrupted"
	codexTurnFailed      = "failed"
	codexEventStarted    = "task_started"
	codexEventComplete   = "task_complete"
	codexEventAborted    = "turn_aborted"
	// codexEventDiff is a turn_* event that neither starts nor ends a turn.
	codexEventDiff        = "turn_diff"
	codexItemFunctionCall = "function_call"
	codexResponseItem     = "response_item"
	codexToolAskUser      = "request_user_input"
)

// codexWaitingForQuestion is the reason shown for a turn waiting on
// request_user_input, codex's tool for asking the person a question.
const codexWaitingForQuestion = "a question from codex"

// codexWaitingForPermission is the reason shown for a turn whose approval
// request the PermissionRequest hook recorded. The hook runs before codex
// approves a request on its own too, so it is not proof that the person is
// asked.
const codexWaitingForPermission = "a permission request from codex"

// codexWaitPermission is the wait signature's kind for such a request.
const codexWaitPermission = "permission_request"

// codexLeftoverMargin is how much earlier than its process's start (which
// ps gives to the second) a turn must have started to be taken as a leftover
// of a process that no longer runs.
const codexLeftoverMargin = 2

var (
	rolloutFileName = regexp.MustCompile(`^rollout-\d{4}-\d{2}-\d{2}T\d{2}-\d{2}-\d{2}-(.+)\.jsonl$`)
	// codexTurnEvent matches every turn event the script hands over;
	// codexKnownEvents are the ones this build reads.
	codexTurnEvent = regexp.MustCompile(`"payload":\{"type":"((?:task|turn)_[a-z_]*)"`)
	codexItemType  = regexp.MustCompile(`"payload":\{"type":"([a-z_]+)"`)
	codexItemName  = regexp.MustCompile(`"name":"([A-Za-z0-9_.-]+)"`)
	codexTurnID    = regexp.MustCompile(`"turn_id":"([^"]+)"`)
	codexTimestamp = regexp.MustCompile(`"timestamp":"([^"]+)"`)
	// codexLineTime is the timestamp a rollout line starts with: its own,
	// not one quoted further in.
	codexLineTime = regexp.MustCompile(`^\{"timestamp":"([^"]+)"`)
)

var codexKnownEvents = map[string]bool{
	codexEventStarted: true, codexEventComplete: true, codexEventAborted: true,
}

// codexKnownStatuses are the thread_turns statuses this build reads.
var codexKnownStatuses = map[string]bool{
	codexTurnInProgress: true, codexTurnCompleted: true, codexTurnInterrupted: true, codexTurnFailed: true,
}

// rolloutSessionID reads the session ID out of a rollout's file name. Only a
// UUID is accepted: the ID is what `codex resume` is given.
func rolloutSessionID(name string) (string, bool) {
	m := rolloutFileName.FindStringSubmatch(name)
	if m == nil || !validUUID.MatchString(m[1]) {
		return "", false
	}
	return m[1], true
}

// parseEtime reads ps's elapsed time, [[dd-]hh:]mm:ss, as seconds; -1 when it
// is not in that form.
func parseEtime(s string) int64 {
	s = strings.TrimSpace(s)
	var days int64
	if d, rest, ok := strings.Cut(s, "-"); ok {
		n, ok := nonNegative(d)
		if !ok {
			return -1
		}
		days, s = n, rest
	}
	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return -1
	}
	var total int64
	for _, part := range parts {
		n, ok := nonNegative(part)
		if !ok {
			return -1
		}
		total = total*60 + n
	}
	return days*86400 + total
}

func nonNegative(s string) (int64, bool) {
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil && n >= 0 && !strings.HasPrefix(s, "+")
}

// parseCodexScanDiagnosticRow reads the fixed diagnostic row the open
// section prints when scan framing is inconsistent.
func parseCodexScanDiagnosticRow(line string) (int, bool) {
	parts := strings.Split(line, "\t")
	if len(parts) != 3 || parts[0] != "X" || parts[1] != "scan-metadata-withheld" {
		return 0, false
	}
	count, err := strconv.Atoi(parts[2])
	if err != nil || count <= 0 {
		return 0, false
	}
	return count, true
}

// parseCodexAgeRow reads a codex/open row that gives only a process's age.
func parseCodexAgeRow(line string) (int, int64, bool) {
	parts := strings.Split(line, "\t")
	if len(parts) != 2 {
		return 0, 0, false
	}
	pid, err := strconv.Atoi(parts[0])
	if err != nil || pid <= 0 {
		return 0, 0, false
	}
	age := parseEtime(parts[1])
	return pid, age, age >= 0
}

// parseCodexOpenRow reads one codex/open row (see codexOpenScript).
func parseCodexOpenRow(line string) (OpenRollout, bool) {
	parts := strings.SplitN(line, "\t", 9)
	if len(parts) < 9 {
		return OpenRollout{}, false
	}
	pid, err := strconv.Atoi(parts[0])
	if err != nil || pid <= 0 {
		return OpenRollout{}, false
	}
	stamp := strings.Fields(parts[2])
	if len(stamp) != 2 {
		return OpenRollout{}, false
	}
	modTime, err1 := strconv.ParseInt(stamp[0], 10, 64)
	size, err2 := strconv.ParseInt(stamp[1], 10, 64)
	if err1 != nil || err2 != nil {
		return OpenRollout{}, false
	}
	path := parts[8]
	name := path[strings.LastIndex(path, "/")+1:]
	sessionID, ok := rolloutSessionID(name)
	if !ok {
		return OpenRollout{}, false
	}
	return OpenRollout{
		PID:     pid,
		Elapsed: parseEtime(parts[1]),
		File:    name,
		Rollout: Rollout{
			File: name, SessionID: sessionID, CWD: transcriptCWD(parts[6]),
			Originator: jsonFragmentString(parts[7], `"originator":`),
			ModTime:    modTime, Size: size,
		},
		Turn: parseCodexTurn(parts[3], parts[4], parts[5]),
	}, true
}

// parseCodexPermissionRow reads one codex/permission row (see
// codexPermissionScript).
func parseCodexPermissionRow(line string) (string, Permission, bool) {
	fields := strings.Fields(line)
	if len(fields) != 3 || !validUUID.MatchString(fields[0]) || !validUUID.MatchString(fields[1]) {
		return "", Permission{}, false
	}
	at, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil || at <= 0 {
		return "", Permission{}, false
	}
	return fields[0], Permission{TurnID: fields[1], At: at * 1000}, true
}

// parseCodexRolloutRow reads one codex/rollouts row (see codexRolloutsScript).
func parseCodexRolloutRow(line string) (Rollout, bool) {
	parts := strings.SplitN(line, "\t", 6)
	if len(parts) < 3 {
		return Rollout{}, false
	}
	modTime, err1 := strconv.ParseInt(parts[0], 10, 64)
	size, err2 := strconv.ParseInt(parts[1], 10, 64)
	if err1 != nil || err2 != nil {
		return Rollout{}, false
	}
	sessionID, ok := rolloutSessionID(parts[2])
	if !ok {
		return Rollout{}, false
	}
	r := Rollout{File: parts[2], SessionID: sessionID, ModTime: modTime, Size: size}
	if len(parts) >= 4 {
		r.CWD = transcriptCWD(parts[3])
	}
	if len(parts) >= 5 {
		r.Originator = jsonFragmentString(parts[4], `"originator":`)
	}
	if len(parts) == 6 {
		r.Version = jsonFragmentString(parts[5], `"cli_version":`)
	}
	return r, true
}

// jsonFragmentString decodes the string of a `"key":"..."` fragment grep
// found, or "".
func jsonFragmentString(fragment, prefix string) string {
	value, ok := strings.CutPrefix(fragment, prefix)
	if !ok {
		return ""
	}
	s, err := strconv.Unquote(value)
	if err != nil {
		return ""
	}
	return s
}

// transcriptCWD decodes the `"cwd":"..."` fragment grep found in a
// transcript. Anything it cannot decode as a JSON string yields "": the
// working directory is only a label and a git lookup key, and a session
// without one is still listed.
func transcriptCWD(fragment string) string {
	value, ok := strings.CutPrefix(fragment, `"cwd":`)
	if !ok {
		return ""
	}
	var cwd string
	if err := json.Unmarshal([]byte(value), &cwd); err != nil {
		return ""
	}
	return cwd
}

// parseCodexTurn reads the thread_turns row ("<status> <started_at>") and the
// two rollout lines of a codex/open row. The lines are cut at 512 bytes, so
// they are searched, not decoded.
func parseCodexTurn(db, event, item string) Turn {
	var turn Turn
	// sqlite3 prints "<status> <started_at>"; anything else is not its answer.
	if status, started, ok := strings.Cut(db, " "); ok && status != "" {
		turn.DBStatus = status
		if n, err := strconv.ParseInt(started, 10, 64); err == nil {
			turn.DBStartedAt = n
		}
	}
	m := codexTurnEvent.FindStringSubmatch(event)
	switch {
	case m == nil || m[1] == codexEventDiff:
	case !codexKnownEvents[m[1]]:
		// Nothing more is read from an event this build does not know.
		turn.UnknownEvent = m[1]
	default:
		turn.Event = m[1]
		id := codexTurnID.FindStringSubmatch(event)
		if id != nil && m[1] == codexEventStarted && validUUID.MatchString(id[1]) {
			turn.TurnID = id[1]
		}
		if ts := codexTimestamp.FindStringSubmatch(event); ts != nil {
			if at, err := time.Parse(time.RFC3339Nano, ts[1]); err == nil {
				turn.EventAt = at.UnixMilli()
			}
		}
	}
	if m := codexItemType.FindStringSubmatch(item); m != nil {
		turn.LastItem = m[1]
		if ts := codexLineTime.FindStringSubmatch(item); ts != nil {
			//mutation:exempt[CONDITIONALS_BOUNDARY] equivalent — at exactly 0 it stores the 0 the field already holds
			if at, err := time.Parse(time.RFC3339Nano, ts[1]); err == nil && at.UnixMilli() > 0 {
				turn.LastItemAt = at.UnixMilli()
			}
		}
		if strings.HasSuffix(m[1], "_call") {
			if name := codexItemName.FindStringSubmatch(item); name != nil {
				turn.LastItemName = name[1]
			}
		}
	}
	return turn
}

// LiveSessions are the interactive codex processes — each in the session
// whose rollout it wrote last, or known only by its pid before it has one —
// and the TUI sessions codex's shared daemon runs.
func (c *Collected) LiveSessions(obs ports.HostObservation) []ports.Session {
	sessions := c.tuiSessions(obs)
	return append(sessions, c.daemonSessions(obs)...)
}

// daemonSessions are the TUI sessions codex's shared app-server daemon
// holds. A TUI started without -c or --no-daemon runs its session there,
// and nothing on the host ties the TUI's process to the session (checked
// with codex-cli 0.157.1 on Linux): the session is a task of its own, which
// no pane can be told to show. The daemon keeps a session's rollout open
// after its TUI has exited, so such a session is not listed as stopped
// while the daemon holds it. A session a TUI holds itself is that TUI's.
func (c *Collected) daemonSessions(obs ports.HostObservation) []ports.Session {
	listed := map[string]bool{}
	for _, o := range c.Open {
		proc, alive := obs.ProcessByPID[o.PID]
		if alive && IsInteractiveCodex(proc.Command, proc.Executable, proc.Args) {
			listed[o.Rollout.SessionID] = true
		}
	}
	var sessions []ports.Session
	for _, o := range c.Open {
		proc, alive := obs.ProcessByPID[o.PID]
		daemonTUISession := alive && isCodexDaemon(proc.Command, proc.Executable, proc.Args) &&
			o.Rollout.Originator == codexOriginatorTUI
		if !daemonTUISession || listed[o.Rollout.SessionID] {
			continue
		}
		listed[o.Rollout.SessionID] = true
		session := ports.Session{
			SessionID: o.Rollout.SessionID,
			Log:       codexLogVersion(o.Rollout),
			CWD:       o.Rollout.CWD,
			PID:       o.PID,
			Location:  ports.Location{Kind: ports.LocationDaemon},
		}
		if o.Elapsed >= 0 {
			session.StartedAt = (obs.Now - o.Elapsed) * 1000
		}
		session.Evidence = c.codexEvidence(obs, session.SessionID, o)
		sessions = append(sessions, session)
	}
	return sessions
}

// tuiSessions are the interactive codex processes.
func (c *Collected) tuiSessions(obs ports.HostObservation) []ports.Session {
	current := map[int]OpenRollout{}
	for _, o := range c.Open {
		prev, seen := current[o.PID]
		// An equal name at an equal time is one file held on two descriptors,
		// whose rows are alike in every field.
		newer := newerCodexRollout(o.Rollout, prev.Rollout)
		if !seen || newer {
			current[o.PID] = o
		}
	}

	var sessions []ports.Session
	seenSessions := map[string]bool{}
	for _, p := range obs.Processes {
		if !IsInteractiveCodex(p.Command, p.Executable, p.Args) {
			continue
		}
		o, ok := current[p.PID]
		if ok && seenSessions[o.Rollout.SessionID] {
			continue
		}
		session := ports.Session{
			CWD: obs.ProcessCWDs[p.PID],
			PID: p.PID,
		}
		elapsed, known := c.Ages[p.PID]
		if ok {
			elapsed, known = o.Elapsed, o.Elapsed >= 0
		}
		if known {
			session.StartedAt = (obs.Now - elapsed) * 1000
		}
		if !ok {
			// A process whose open rollout could not be read may well have
			// a session: what state it is in is not known.
			session.Evidence = []domainagent.Evidence{
				{Source: domainagent.SourceProcess, Reading: domainagent.ReadingRunning},
			}
			if !c.unreadable[p.PID] {
				session.Evidence = append(session.Evidence, domainagent.Evidence{
					Source: domainagent.SourceStateFile, Reading: domainagent.ReadingNoSession,
				})
			}
			sessions = append(sessions, session)
			continue
		}
		seenSessions[o.Rollout.SessionID] = true
		session.SessionID = o.Rollout.SessionID
		session.Log = codexLogVersion(o.Rollout)
		if o.Rollout.CWD != "" {
			session.CWD = o.Rollout.CWD
		}
		session.Evidence = c.codexEvidence(obs, session.SessionID, o)
		sessions = append(sessions, session)
	}
	return sessions
}

// codexEvidence reads a running codex session's state evidence from its
// newest turn. thread_turns is read when it has a status this build knows;
// else the rollout's last turn event. A turn that started before the process
// did is left over from a codex that was killed mid-turn — such a turn stays
// inProgress for good, and resuming the session writes no new turn until it
// is given one — so the session is idle. An approval request the permission
// hook recorded for the turn in progress is the hook's evidence.
func (c *Collected) codexEvidence(
	obs ports.HostObservation, sessionID string, o OpenRollout,
) []domainagent.Evidence {
	inProgress, finished, startedMillis := codexTurnStatus(o.Turn)
	modTime := o.Rollout.ModTime * 1000
	turn := domainagent.Evidence{Source: domainagent.SourceStateFile, Reading: domainagent.ReadingUnrecognized}
	switch {
	case inProgress && o.Elapsed >= 0 && startedMillis > 0 &&
		startedMillis < (obs.Now-o.Elapsed-codexLeftoverMargin)*1000:
		turn.Reading, turn.Since = domainagent.ReadingIdle, modTime
	case inProgress && o.Turn.LastItem == codexItemFunctionCall && o.Turn.LastItemName == codexToolAskUser:
		turn.Reading, turn.Since = domainagent.ReadingWaiting, modTime
		turn.WaitingFor = codexWaitingForQuestion
		// The question's own time, which a second question in the same
		// turn does not share; the rollout's mtime moves with every write.
		turn.WaitStart, turn.WaitKind = o.Turn.LastItemAt, codexToolAskUser
	case inProgress:
		turn.Reading, turn.Since = domainagent.ReadingBusy, startedMillis
	case finished:
		turn.Reading, turn.Since = domainagent.ReadingIdle, modTime
	}
	evidence := []domainagent.Evidence{
		{Source: domainagent.SourceProcess, Reading: domainagent.ReadingRunning},
		turn,
	}
	if inProgress && codexPermissionOfTurn(c.Permissions[sessionID], o.Turn.TurnID, startedMillis) {
		at := c.Permissions[sessionID].At
		evidence = append(evidence, domainagent.Evidence{
			Source: domainagent.SourceHook, Reading: domainagent.ReadingWaiting, Since: at,
			WaitingFor: codexWaitingForPermission, WaitStart: at, WaitKind: codexWaitPermission,
		})
	}
	return evidence
}

// InspectFormats reports the codex rows that could not be read, and the
// thread_turns statuses and turn events this build does not know, once per
// session a live codex process holds open, on however many descriptors. The
// versions are the listed rollouts'.
func (c *Collected) InspectFormats(obs ports.HostObservation) ports.FormatFacts {
	facts := ports.FormatFacts{Observations: append([]ports.FormatObservation(nil), c.malformed...)}
	sessions := map[string]bool{}
	for _, o := range c.Open {
		if proc, alive := obs.ProcessByPID[o.PID]; !alive ||
			!IsCodexProgram(proc.Command, proc.Executable, proc.Args) || sessions[o.Rollout.SessionID] {

			continue
		}
		sessions[o.Rollout.SessionID] = true
		if o.Turn.DBStatus != "" && !codexKnownStatuses[o.Turn.DBStatus] {
			facts.Observations = append(facts.Observations, ports.FormatObservation{
				Kind: ports.FormatUnknownStatus, Example: "status " + strconv.Quote(o.Turn.DBStatus),
			})
		}
		if o.Turn.UnknownEvent != "" {
			facts.Observations = append(facts.Observations, ports.FormatObservation{
				Kind: ports.FormatUnknownEvent, Example: "event " + strconv.Quote(o.Turn.UnknownEvent),
			})
		}
	}
	for _, rollout := range c.Rollouts {
		facts.Versions = append(facts.Versions, ports.FormatVersion{Version: rollout.Version, At: rollout.ModTime})
	}
	return facts
}

// codexPermissionOfTurn reports whether record is a request of the turn in
// progress: by its ID, or, when the turn's task_started is out of the
// rollout's tail and the ID unknown, by being made since the turn started.
func codexPermissionOfTurn(record Permission, turnID string, startedMillis int64) bool {
	if turnID != "" {
		return record.TurnID == turnID
	}
	return startedMillis > 0 && record.At >= startedMillis
}

// codexTurnStatus reads whether the newest turn is in progress or finished,
// and when it started (Unix milliseconds, 0 unknown). Neither is set when
// nothing says.
func codexTurnStatus(turn Turn) (inProgress, finished bool, startedMillis int64) {
	switch turn.DBStatus {
	case codexTurnInProgress:
		return true, false, turn.DBStartedAt * 1000
	case codexTurnCompleted, codexTurnInterrupted, codexTurnFailed:
		return false, true, 0
	case "":
	default:
		// A status this build does not know: the rollout's older event
		// does not stand in for it (issue #373).
		return false, false, 0
	}
	switch turn.Event {
	case codexEventStarted:
		return true, false, turn.EventAt
	case codexEventComplete, codexEventAborted:
		return false, true, 0
	}
	return false, false, 0
}

// heldSessions is every session whose rollout a live codex process
// holds open, current or not: none of them is stopped.
func (c *Collected) heldSessions(obs ports.HostObservation) map[string]bool {
	held := map[string]bool{}
	for _, o := range c.Open {
		if proc, alive := obs.ProcessByPID[o.PID]; alive && IsCodexProgram(proc.Command, proc.Executable, proc.Args) {
			held[o.Rollout.SessionID] = true
		}
	}
	return held
}

// isCodexDaemon reports whether a process is codex's app-server: its
// executable base name is codex and its first positional argument is
// app-server, as for the shared daemon (`codex app-server --listen unix://
// --managed-daemon`).
func isCodexDaemon(command, executable string, exactArgv ...[]string) bool {
	if !IsCodexProgram(command, executable, exactArgv...) {
		return false
	}
	return CodexSubcommand(command, executable, exactArgv...) == appServerSubcommand
}

func codexLogVersion(r Rollout) *ports.LogVersion {
	return &ports.LogVersion{File: r.File, ModTime: r.ModTime, Size: r.Size}
}

func newerCodexRollout(a, b Rollout) bool {
	if a.ModTime != b.ModTime {
		//mutation:exempt[CONDITIONALS_BOUNDARY] equivalent — the guard excludes equal modification times
		return a.ModTime > b.ModTime
	}
	if a.Size != b.Size {
		//mutation:exempt[CONDITIONALS_BOUNDARY] equivalent — the guard excludes equal sizes
		return a.Size > b.Size
	}
	//mutation:exempt[CONDITIONALS_BOUNDARY] unreachable — equal file/version keys are identical collected rows
	return a.File > b.File
}
