package hostlink

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"panemux/internal/ports"
)

// collectScript is the one command the dashboard runs on every host, local
// or remote, to learn which agent sessions exist there, and attentionScript
// the part of it the input-wait notifications run (issue #278), without the
// stopped sessions' sections. Both are composed once, at startup, from Go
// constants and any validated panemux-host facts an adapter owns: the common
// sections below and the sections each collect adapter (collect_adapters.go)
// declares. No value from a request, a config file or a remote host is ever
// spliced into them, and they reach the shell on stdin (`sh -s`), not as an
// argument, so the remote login shell never parses them. See
// docs/security/tasks.md.
//
// They read only what the agents themselves write and what `ps`/`tmux`
// report, and never fail as a whole: every probe that can be missing on a
// host (no tmux, no ~/.claude, BSD stat) is allowed to print nothing. Their
// output is a line protocol parsed by parseCollectOutput:
//
//	::panemux-tasks v2           header; anything before it is ignored
//	::now <unix seconds>         the host's own clock
//	::section <agent>/<name>     an adapter's live section, in registration order
//	::section ps                 "<pid> <ppid> <command>", this user's processes only
//	::section exe                "<pid> <executable value>" for the same processes when reported
//	::section tmux               "<pane pid> <window active>:<pane active> <tmux session name>"
//	::section cwd                "<pid> <cwd>" for this user's processes that may be agents
//	::section argv               "<pid> <hex bytes of NUL-separated argv>" for those processes on /proc hosts
//	::section env                "<pid> <PANEMUX_PANE_ID>" for the same processes, when set
//	::section <agent>/<name>     an adapter's stopped section (collectScript only)
//	::file <name>                starts a file, in a section that declares files
//	::end                        the output is complete
//
// The common sections carry no namespace; an adapter's are named after its
// agent's ID, which cannot hold a "/", so the two never collide. Every
// section the run declares must appear before "::end", or the host's
// collection fails: a section a host did not report is not taken as empty.
// The version changes when the directives' grammar or a common section's
// rows change, not when an adapter adds a section; script and parser ship
// in one binary, so it only tells a mismatched output apart.
//
// An adapter's live sections come before the common ones, so a session
// file or an open rollout is read before `ps` lists the processes: a
// process that exits in between is then not listed, rather than listed
// without its session.
//
// "Processes that may be agents" are those whose executable path components
// match the prefilter composed from the adapters' process hints. The legacy
// argv[0]/first-argument command match remains as a fallback for interpreters
// and shells, whose own executable path is not the agent's. The prefilter only
// narrows the per-process probes; which processes are agents is decided in Go
// by each agent's task rule, and TestCollectPrefilter_CoversEveryTaskRule
// keeps the prefilter wide enough.
//
// The env section names the pane an agent outside tmux was started from
// (issue #254). It is read from the process's initial environment, which on
// Linux is /proc/<pid>/environ; a host that has neither it nor the macOS
// reading below reports nothing. Entries there are NUL-separated and a value
// may itself hold newlines, so newlines become \001 before NULs become
// newlines: a line inside another variable's value can then never start a
// row, and a value carrying \001 fails validPaneID.
//
// On macOS (issue #263) the environment is read with `ps -E`, which prints
// the arguments, a space, and the NAME=value entries joined by spaces, with
// nothing to tell an argument or a value from an entry. The arguments
// `ps -o command=` reports are removed from the front — output that does not
// start with them followed by a space is not read — and the value is taken
// only when exactly one " PANEMUX_PANE_ID=" is left, up to the next space; two
// or more may be another variable's value, so none is taken. The shell keeps
// only a value of validPaneID's characters, so a newline in it cannot start a
// row. macOS shows no environment for Apple's own binaries or another user's
// processes; those report nothing.
//
// The value is untrusted — any process of the user can set it — and is
// checked against validPaneID here and against the panes it names in the
// browser.
// collectPreamble starts every run: the header, the host's clock, and the
// shell helpers the sections share (uid, mtime printing a file's modification
// time and size, exe printing a process's executable value, and exe_value_safe
// keeping a control character in a process-controlled path out of the line
// protocol).
const collectPreamble = `LC_ALL=C
export LC_ALL
printf '\n::panemux-tasks v2\n'
echo "::now $(date +%s)"
uid=$(id -u)
if stat -c %Y / >/dev/null 2>&1; then
	mtime() { stat -c '%Y %s' "$1"; }
	mtime_batch() { stat -c '%Y %s	%n' "$@"; }
else
	mtime() { stat -f '%m %z' "$1"; }
	mtime_batch() { stat -f '%m %z	%N' "$@"; }
fi
if [ "$(uname -s 2>/dev/null)" != Darwin ] && [ -d /proc ]; then
	use_proc_exe=yes
else
	use_proc_exe=no
fi
exe_value_safe() {
	case $1 in ''|*[[:cntrl:]]*) return 1 ;; esac
	printf '%s\n' "$1"
}

# lsof prints control bytes in file names as printable escapes rather than
# raw bytes. Drop those name rows before a consumer mistakes the escaped
# representation for a safe path; caret notation is ambiguous and fails closed.
lsof_names_without_controls() {
	awk '
		function encoded_control(s,   i, bs, c, hex) {
			if (s ~ /[[:cntrl:]]/) return 1
			if (s ~ /\^[@-_]/) return 1
			i = 1
			while (i <= length(s)) {
				if (substr(s, i, 1) != "\\") { i++; continue }
				bs = 0
				while (substr(s, i + bs, 1) == "\\") bs++
				i += bs
				if (bs % 2 == 0) continue
				c = substr(s, i, 1)
				if (c ~ /^[bfrnt]$/) return 1
				if (c == "x") {
					hex = substr(s, i + 1, 2)
					if (hex ~ /^(0[0-9a-fA-F]|1[0-9a-fA-F]|7[fF])$/) return 1
				}
			}
			return 0
		}
		/^n/ { if (!encoded_control(substr($0, 2))) print; next }
		{ print }
	'
}
exe() {
	case $1 in ''|*[!0-9]*) return 1 ;; esac
	if [ "$use_proc_exe" = yes ]; then
		x=$(readlink "/proc/$1/exe" 2>/dev/null)
		if [ -z "$x" ]; then return 1; fi
		exe_value_safe "${x% (deleted)}"
	else
		x=$(ps -p "$1" -o comm= 2>/dev/null) && exe_value_safe "$x"
	fi
}
argv_hex() {
	case $1 in ''|*[!0-9]*) return 1 ;; esac
	[ "$use_proc_exe" = yes ] || return 1
	h=$(dd if="/proc/$1/cmdline" bs=65537 count=1 2>/dev/null |
		od -An -v -tx1 2>/dev/null | tr -d '[:space:]' | tr 'A-F' 'a-f')
	case $h in ''|*[!0-9a-f]*) return 1 ;; esac
	[ $(( ${#h} % 2 )) -eq 0 ] || return 1
	# At most 64 KiB of argv is carried; one more byte is read so an
	# over-limit command line is left to the legacy command fallback.
	[ ${#h} -le 131072 ] || return 1
	printf '%s\n' "$h"
}
`

const collectEnd = `echo '::end'
exit 0
`

const (
	collectHeader   = "::panemux-tasks v2"
	directivePrefix = "::"
	sectionPS       = "ps"
	sectionExe      = "exe"
	sectionTmux     = "tmux"
	sectionCWD      = "cwd"
	sectionArgv     = "argv"
	sectionEnv      = "env"
)

const psSectionScript = `process_rows=$(ps -U "$uid" -o pid=,ppid=,command= 2>/dev/null)
if [ -n "$process_rows" ]; then printf '%s\n' "$process_rows"; fi
`

const exeSectionScript = `if [ "$use_proc_exe" = yes ]; then
	exe_scan=$(ps -U "$uid" -o pid=,exe= 2>/dev/null | awk '{
		pid = $1
		line = $0
		sub(/^[ ]*[0-9]+[ ]+/, "", line)
		if (line == "" || line == "-" || line ~ /[[:cntrl:]]/) next
		sub(/ \(deleted\)$/, "", line)
		if (line ~ /\?/) print "Q\t" pid; else print "E\t" pid "\t" line
	}')
	if [ -n "$exe_scan" ]; then
		process_exes=$(printf '%s\n' "$exe_scan" | awk -F '\t' '$1 == "E" { print $2 " " $3 }')
		questioned_exes=$(printf '%s\n' "$exe_scan" | awk -F '\t' '$1 == "Q" { print $2 }')
		if [ -n "$questioned_exes" ]; then
			exact_exes=$(printf '%s\n' "$questioned_exes" |
			while read -r pid; do
				x=$(exe "$pid") || continue
				[ -n "$x" ] && printf '%s %s\n' "$pid" "$x"
			done)
			if [ -n "$exact_exes" ]; then
				if [ -n "$process_exes" ]; then
					process_exes="$process_exes
$exact_exes"
				else
					process_exes=$exact_exes
				fi
			fi
		fi
	fi
	if [ -z "$exe_scan" ]; then
		process_exes=$(ps -U "$uid" -o pid= 2>/dev/null |
			awk '$1 ~ /^[0-9]+$/ { print $1 }' |
			while read -r pid; do
				x=$(exe "$pid") || continue
				[ -n "$x" ] && printf '%s %s\n' "$pid" "$x"
			done)
	fi
else
	process_exes=$(ps -U "$uid" -o pid=,comm= 2>/dev/null |
		while read -r pid x; do
			[ "$pid" -gt 0 ] 2>/dev/null || continue
			x=$(exe_value_safe "$x") || continue
			[ -n "$x" ] && printf '%s %s\n' "$pid" "$x"
		done)
fi
if [ -n "$process_exes" ]; then printf '%s\n' "$process_exes"; fi
`

const tmuxSectionScript = `
tmux list-panes -a -F '#{pane_pid} #{window_active}:#{pane_active} #{session_name}' 2>/dev/null
`

const cwdSectionScriptBeforeCS = `agents=$(
	{
		printf '%s\n' "$process_exes" |
			awk '{ line = $0; pid = $1; sub(/^[ ]*[0-9]+[ ]+/, "", line); print "E\t" pid "\t" line }'
		printf '%s\n' "$process_rows" |
			awk '{ line = $0; pid = $1; sub(/^[ ]*[0-9]+[ ]+[0-9]+[ ]+/, "", line); print "C\t" pid "\t" line }'
	} | awk -F '\t' -v cs='`

const cwdSectionScriptBetweenCS = `' -v ci='`
const cwdSectionScriptBetweenCI = `' -v css='`
const cwdSectionScriptBetweenCSS = `' -v cis='`

const cwdSectionScriptAfterCIS = `' '
	function hinted(text, commandText,   n, parts, i, part, words, lower) {
		# A script path can itself contain spaces, so the whitespace
		# fallback below can cut it before the agent component. Slash-led
		# hints are literal path fragments the driver declares for that case;
		# they only widen the probe set, while the task rule examines the
		# exact argv or the fallback itself.
		if (css != "" && text ~ "(" css ")([ \t]|$)") return 1
		lower = tolower(text)
		if (cis != "" && lower ~ "(" cis ")([ \t]|$)") return 1
		if (commandText) {
			# The legacy command fallback is argv[0] and its first
			# argument only: an agent name later in the command line
			# does not make the process a candidate.
			split(text, words, /[ \t]+/)
			text = words[1] " " words[2]
		}
		n = split(text, parts, "/")
		for (i = 1; i <= n; i++) {
			part = parts[i]
			if (commandText) sub(/[ \t].*$/, "", part)
			if (cs != "" && part ~ "^(" cs ")(-.*)?$") return 1
			part = tolower(part)
			if (ci != "" && part ~ "^(" ci ")(-.*)?$") return 1
		}
		return 0
	}
	function candidate(exe, cmd) {
		if (hinted(exe, 0)) return 1
		# An interpreter or shell has an executable path of its own, so
		# keep the legacy argv[0]/first-argument fallback beside the
		# executable check. Probing too much is harmless here; the task
		# rules still decide the agent from the full executable path.
		return hinted(cmd, 1)
	}
	$1 == "E" { exe[$2] = $3; next }
	$1 == "C" { cmd[$2] = $3; next }
	END { for (pid in cmd) if (candidate(exe[pid], cmd[pid])) print pid }
'
)
if [ -n "$agents" ]; then
	if [ "$(uname -s 2>/dev/null)" != Darwin ] && [ -d /proc/$$/fd ]; then
		for pid in $agents; do
			c=$(readlink "/proc/$pid/cwd" 2>/dev/null)
			if c=$(exe_value_safe "$c"); then printf '%s %s\n' "$pid" "$c"; fi
		done
	else
		agent_pids=$(printf '%s\n' "$agents" |
			awk '$1 ~ /^[0-9]+$/ { if (s != "") s = s ","; s = s $1 } END { print s }')
		if [ -n "$agent_pids" ]; then
			lsof -n -P -a -p "$agent_pids" -d cwd -Fpn 2>/dev/null | lsof_names_without_controls | awk '
				/^p[0-9]+$/ { pid = substr($0, 2); seen = 0; next }
				/^n/ && pid != "" && !seen {
					seen = 1
					c = substr($0, 2)
					if (c != "") print pid " " c
				}'
		fi
	fi
fi
`

func cwdSectionScript(
	caseSensitive, caseInsensitive, substringsCaseSensitive, substringsCaseInsensitive string,
) string {
	return cwdSectionScriptBeforeCS + caseSensitive + cwdSectionScriptBetweenCS +
		caseInsensitive + cwdSectionScriptBetweenCI + substringsCaseSensitive +
		cwdSectionScriptBetweenCSS + substringsCaseInsensitive + cwdSectionScriptAfterCIS
}

// argvSectionScript carries exact argv only for the processes the prefilter
// already selected as possible agents. Hex framing keeps NULs, newlines and
// other argument bytes out of the line protocol; Go accepts only complete
// NUL-terminated argv and otherwise leaves the legacy command fallback.
const argvSectionScript = `if [ "$use_proc_exe" = yes ] && [ -n "$agents" ]; then
	for pid in $agents; do
		h=$(argv_hex "$pid") || continue
		printf '%s %s\n' "$pid" "$h"
	done
fi
`

const envSectionScript = `if [ "$(uname -s 2>/dev/null)" = Darwin ]; then
	agent_pids=
	for pid in $agents; do
		case $pid in ''|*[!0-9]*) continue ;; esac
		if [ -z "$agent_pids" ]; then agent_pids=$pid; else agent_pids="$agent_pids,$pid"; fi
	done
	if [ -n "$agent_pids" ]; then
		args_rows=$(ps -p "$agent_pids" -o pid=,command= 2>/dev/null)
		full_rows=$(ps -E -p "$agent_pids" -o pid=,command= 2>/dev/null)
		if [ -n "$args_rows" ] && [ -n "$full_rows" ]; then
			{
				printf '%s\n' "$args_rows"
				printf '%s\n' Z
				printf '%s\n' "$full_rows"
			} | awk '
				$0 == "Z" { fullpart = 1; next }
				{
					pid = $1
					line = $0
					sub(/^[ ]*[0-9]+[ ]+/, "", line)
					if (fullpart) {
						full[pid] = line
					} else {
						order[++n] = pid
						args[pid] = line
					}
				}
				END {
					for (i = 1; i <= n; i++) {
						pid = order[i]
						a = args[pid]
						f = full[pid]
						if (a == "" || index(f, a) != 1) continue
						rest = substr(f, length(a) + 1)
						if (substr(rest, 1, 1) != " ") continue
						probe = rest
						count = gsub(/ PANEMUX_PANE_ID=/, " ", probe)
						if (count != 1) continue
						pos = index(rest, " PANEMUX_PANE_ID=")
						v = substr(rest, pos + length(" PANEMUX_PANE_ID="))
						sub(/ .*$/, "", v)
						if (v ~ /^[A-Za-z0-9_.-]+$/) print pid " " v
					}
				}'
		else
			for pid in $agents; do
				args=$(ps -p "$pid" -o command= 2>/dev/null)
				[ -n "$args" ] || continue
				full=$(ps -E -p "$pid" -o command= 2>/dev/null)
				case $full in
				"$args"*) rest=${full#"$args"} ;;
				*) continue ;;
				esac
				case $rest in
				" "*) ;;
				*) continue ;;
				esac
				case $rest in
				*" PANEMUX_PANE_ID="*" PANEMUX_PANE_ID="*) continue ;;
				*" PANEMUX_PANE_ID="*) v=${rest#*" PANEMUX_PANE_ID="} ;;
				*) continue ;;
				esac
				v=${v%% *}
				case $v in
				'' | *[!A-Za-z0-9_.-]*) continue ;;
				esac
				echo "$pid $v"
			done
		fi
	fi
else
	for pid in $agents; do
		v=$(tr '\n\000' '\001\n' <"/proc/$pid/environ" 2>/dev/null | grep -m 1 '^PANEMUX_PANE_ID=')
		if [ -n "$v" ]; then echo "$pid ${v#PANEMUX_PANE_ID=}"; fi
	done
fi
`

// commonSections are the sections every run has, whatever agents are
// registered. The prefilters are alternations of normalized process-hint
// path components and slash-led command path fragments, split by whether
// their agent's task rule is case-sensitive.
func commonSections(
	caseSensitive, caseInsensitive, substringsCaseSensitive, substringsCaseInsensitive string,
) []ports.CollectSection {
	return []ports.CollectSection{
		{Name: sectionPS, Script: psSectionScript},
		{Name: sectionExe, Script: exeSectionScript},
		{Name: sectionTmux, Script: tmuxSectionScript},
		{Name: sectionCWD, Script: cwdSectionScript(
			caseSensitive, caseInsensitive, substringsCaseSensitive, substringsCaseInsensitive,
		)},
		{Name: sectionArgv, Script: argvSectionScript},
		{Name: sectionEnv, Script: envSectionScript},
	}
}

// rawSnapshot is one host's collection output, parsed but not interpreted.
type rawSnapshot struct {
	ProcessCWDs map[int]string
	// PaneIDs is the PANEMUX_PANE_ID each agent process was started with,
	// already limited to validPaneID.
	PaneIDs map[int]string
	// Agents is each collect adapter's own part of the output, by agent.
	Agents      map[string]ports.AgentCollection
	Processes   []process
	ProcessExes map[int]string
	ProcessArgv map[int][]string
	TmuxPanes   []tmuxPane
	Now         int64
}

// process is the collection's own name for the ports process row.
type process = ports.Process

type tmuxPane = ports.TmuxPane

// validPaneID is the PANEMUX_PANE_ID value collection keeps. It matches
// internal/session's validPaneEnvID, the only IDs a pane's shell is given.
var validPaneID = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)

// collection is the port value without the parser's intermediate executable
// and argv indexes.
func (raw rawSnapshot) collection() ports.HostCollection {
	return ports.HostCollection{
		ProcessCWDs: raw.ProcessCWDs,
		PaneIDs:     raw.PaneIDs,
		Agents:      raw.Agents,
		Processes:   raw.Processes,
		TmuxPanes:   raw.TmuxPanes,
		Now:         raw.Now,
	}
}

// parseCollectOutput reads the output of run's script. It fails only when
// the output as a whole cannot be trusted — no header, no clock, no
// terminating "::end" (a dropped connection mid-run), a directive or a
// section it does not know, or a section run declares that is missing. A
// malformed row inside a section is skipped: one odd `ps` line must not hide
// every task on the host.
func parseCollectOutput(out []byte, run collectRun) (rawSnapshot, error) {
	lines := strings.Split(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n")

	start := -1
	for i, line := range lines {
		if line == collectHeader {
			start = i + 1
			break
		}
	}
	//mutation:exempt[CONDITIONALS_BOUNDARY] equivalent — start is -1 or a line index plus one, never 0
	if start < 0 {
		return rawSnapshot{}, errors.New("task collection output has no header")
	}

	p := collectParser{run: run, seen: map[string]bool{}, raw: rawSnapshot{
		ProcessCWDs: map[int]string{},
		PaneIDs:     map[int]string{},
		Agents:      make(map[string]ports.AgentCollection, len(run.adapters)),
		ProcessExes: map[int]string{},
		ProcessArgv: map[int][]string{},
	}}
	for _, r := range run.adapters {
		p.raw.Agents[r.id] = r.adapter.NewCollection()
	}
	for _, line := range lines[start:] {
		var err error
		if strings.HasPrefix(line, directivePrefix) {
			err = p.directive(line)
		} else {
			err = p.row(line)
		}
		if err != nil {
			return rawSnapshot{}, err
		}
		if p.complete {
			break
		}
	}

	if !p.complete {
		return rawSnapshot{}, errors.New("task collection output ended early")
	}
	if !p.haveNow {
		return rawSnapshot{}, errors.New("task collection output has no clock")
	}
	for i := range p.raw.Processes {
		p.raw.Processes[i].Executable = p.raw.ProcessExes[p.raw.Processes[i].PID]
		p.raw.Processes[i].Args = p.raw.ProcessArgv[p.raw.Processes[i].PID]
	}
	return p.raw, nil
}

// collectParser is parseCollectOutput's position in the output.
type collectParser struct {
	seen     map[string]bool
	file     *collectedFile
	run      collectRun
	section  plannedSection
	raw      rawSnapshot
	haveNow  bool
	complete bool
	inside   bool
}

// collectedFile is a file being read in a section that declares files.
type collectedFile struct {
	name string
	data []byte
}

func (p *collectParser) directive(line string) error {
	directive, arg, _ := strings.Cut(strings.TrimPrefix(line, directivePrefix), " ")
	switch directive {
	case "now":
		now, err := strconv.ParseInt(arg, 10, 64)
		if err != nil {
			return fmt.Errorf("task collection clock %q: %w", arg, err)
		}
		p.raw.Now = now
		p.haveNow = true
	case "section":
		p.flush()
		section, ok := p.run.byName[arg]
		if !ok {
			return fmt.Errorf("task collection output has unknown section %q", arg)
		}
		p.section, p.inside = section, true
		p.seen[arg] = true
	case "file":
		if !p.inside || !p.section.files {
			return errors.New("task collection output has a file in a section that takes none")
		}
		p.flush()
		p.file = &collectedFile{name: arg}
	case "end":
		p.flush()
		for _, name := range p.run.sections {
			if !p.seen[name] {
				return fmt.Errorf("task collection output is missing section %q", name)
			}
		}
		p.complete = true
	default:
		return fmt.Errorf("task collection output has unknown directive %q", line)
	}
	return nil
}

// flush hands the file being read, if any, to its adapter.
func (p *collectParser) flush() {
	if p.file != nil {
		data := []byte(strings.TrimSpace(string(p.file.data)))
		p.raw.Agents[p.section.agent].AddFile(p.section.name, p.file.name, data)
		p.file = nil
	}
}

func (p *collectParser) row(line string) error {
	switch {
	case !p.inside:
		if strings.TrimSpace(line) != "" {
			return errors.New("task collection output has data outside a section")
		}
	case p.section.files:
		if p.file == nil {
			if strings.TrimSpace(line) == "" {
				return nil
			}
			return errors.New("task collection output has file data before a file name")
		}
		p.file.data = append(p.file.data, line...)
		p.file.data = append(p.file.data, '\n')
	case p.section.agent != "":
		p.raw.Agents[p.section.agent].AddRow(p.section.name, line)
	default:
		p.raw.addRow(p.section.name, line)
	}
	return nil
}

// addRow reads one row of a common section.
func (raw *rawSnapshot) addRow(section, line string) {
	switch section {
	case sectionPS:
		if p, ok := parseProcessRow(line); ok {
			raw.Processes = append(raw.Processes, p)
		}
	case sectionTmux:
		if pid, rest, ok := leadingPID(line); ok && rest != "" {
			selected := false
			active, name, _ := strings.Cut(rest, " ")
			switch active {
			case "0:0", "0:1", "1:0", "1:1":
				rest, selected = name, active == "1:1"
			}
			raw.TmuxPanes = append(raw.TmuxPanes, tmuxPane{PanePID: pid, Session: rest, Selected: selected})
		}
	case sectionExe:
		if pid, rest, ok := leadingPID(line); ok && rest != "" {
			raw.ProcessExes[pid] = rest
		}
	case sectionArgv:
		if pid, argv, ok := parseArgvRow(line); ok {
			raw.ProcessArgv[pid] = argv
		}
	case sectionCWD:
		if pid, rest, ok := leadingPID(line); ok && rest != "" {
			raw.ProcessCWDs[pid] = rest
		}
	case sectionEnv:
		if pid, rest, ok := leadingPID(line); ok && validPaneID.MatchString(rest) {
			raw.PaneIDs[pid] = rest
		}
	}
}

// parseArgvRow reads "<pid> <hex>". The hex bytes are the exact argv of a
// Linux process in /proc/<pid>/cmdline form: NUL-separated and ending in NUL.
// Requiring the terminator keeps an over-limit read from becoming truncated
// arguments; malformed rows are skipped like the other common-section rows.
func parseArgvRow(line string) (int, []string, bool) {
	pid, rest, ok := leadingPID(line)
	if !ok || rest == "" {
		return 0, nil, false
	}
	data, err := hex.DecodeString(rest)
	if err != nil || len(data) == 0 || data[len(data)-1] != 0 {
		return 0, nil, false
	}
	parts := bytes.Split(data[:len(data)-1], []byte{0})
	if len(parts) == 0 || len(parts[0]) == 0 {
		return 0, nil, false
	}
	argv := make([]string, len(parts))
	for i, part := range parts {
		argv[i] = string(part)
	}
	return pid, argv, true
}

// leadingPID splits "<pid> <rest>" and reports whether the pid parsed.
func leadingPID(line string) (int, string, bool) {
	head, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
	pid, err := strconv.Atoi(head)
	if err != nil || pid <= 0 {
		return 0, "", false
	}
	return pid, strings.TrimSpace(rest), true
}

func parseProcessRow(line string) (process, bool) {
	pidText, rest := nextProcessField(line)
	ppidText, command := nextProcessField(rest)
	if command == "" {
		return process{}, false
	}
	pid, err := strconv.Atoi(pidText)
	// pid 0 (macOS lists kernel_task) is no process an agent can run under,
	// and dropping it keeps the parent walk from ever stepping onto it.
	if err != nil || pid <= 0 {
		return process{}, false
	}
	ppid, err := strconv.Atoi(ppidText)
	if err != nil {
		return process{}, false
	}
	return process{PID: pid, PPID: ppid, Command: command}, true
}

// nextProcessField returns the first whitespace-separated field of s and the
// rest with only the separating whitespace removed. Unlike strings.Fields, it
// leaves the command's later spacing intact, so a command can be matched with
// an executable path containing spaces.
func nextProcessField(s string) (string, string) {
	s = strings.TrimLeft(s, " \t")
	end := len(s)
	for i, r := range s {
		if r == ' ' || r == '\t' {
			end = i
			break
		}
	}
	return s[:end], strings.TrimLeft(s[end:], " \t")
}
