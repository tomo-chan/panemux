package devin

import (
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"

	"panemux/internal/ports"
)

// validPaneWorkdirPath is the same absolute-path allowlist panemux applies to
// every host-reported path before it can influence pane metadata.
var validPaneWorkdirPath = regexp.MustCompile(`^(/[^;|&$` + "`" + `'"<>()\[\]{}!\\\x00-\x1f\x7f]*)+$`)

// Locate reads the session lock Devin CLI writes for the interactive process
// or its `devin acp` descendant.
func (Driver) Locate(h ports.WorkdirHost, pid int) (ports.WorkdirSession, bool, error) {
	sessionID, cwd, err := devinSessionForPID(h, pid)
	if err != nil {
		return ports.WorkdirSession{}, false, err
	}
	if sessionID == "" && cwd == "" {
		return ports.WorkdirSession{}, false, nil
	}
	return ports.WorkdirSession{
		Host: h.HostKey(), Agent: AgentID, SessionID: sessionID,
		PID: pid, CWD: cwd,
	}, true, nil
}

// Workdirs uses the working directory Devin recorded in its sessions database,
// locating it through the process when a task-supplied session does not carry it.
func (d Driver) Workdirs(h ports.WorkdirHost, s ports.WorkdirSession) ([]string, error) {
	if s.CWD == "" {
		located, ok, err := d.Locate(h, s.PID)
		if err != nil || !ok {
			return nil, err
		}
		s.CWD = located.CWD
	}
	if s.CWD == "" {
		return nil, nil
	}
	return []string{s.CWD}, nil
}

// devinSessionForPID finds the lock file recording pid or its `devin acp`
// descendant, then reads the session's recorded working directory when the
// SQLite database is available. A remote host answers through one fixed
// composite script because splitting the lock scan, descendant walk, and SQL
// read into separate round trips would change the host-visible command and
// the state the answer is atomic over.
func devinSessionForPID(h ports.WorkdirHost, pid int) (string, string, error) {
	if runner, ok := h.(ports.WorkdirScriptRunner); ok {
		out, err := runner.RunWorkdirScript(fmt.Sprintf(devinWorkdirLookupScript, pid))
		if err != nil {
			return "", "", err //nolint:wrapcheck // preserve the remote lookup error
		}
		return parseDevinSessionAnswer(out)
	}
	return localDevinSessionForPID(h, pid)
}

func localDevinSessionForPID(h ports.WorkdirHost, pid int) (string, string, error) {
	processes, err := h.Processes()
	if err != nil {
		return "", "", fmt.Errorf("list processes for devin session: %w", err)
	}
	candidatePIDs := map[int]bool{}
	for _, candidate := range descendantWorkdirPIDs(processes, pid) {
		candidatePIDs[candidate] = true
	}

	locksDir := ports.HomeWorkdirPath(".local/share/devin/cli/session_locks", "")
	names, err := h.ListFileNames(locksDir, ".lock")
	if err != nil {
		return "", "", err //nolint:wrapcheck // preserve the lock listing error
	}

	for _, name := range names {
		sessionID := strings.TrimSuffix(name, ".lock")
		if !validDevinSessionID.MatchString(sessionID) {
			continue
		}
		data, err := h.ReadFile(locksDir.Join(name))
		if err != nil {
			continue
		}
		lockPID, err := strconv.Atoi(strings.TrimSpace(string(data)))
		if err != nil || !candidatePIDs[lockPID] {
			continue
		}

		cwd, err := devinSessionCWD(h, sessionID)
		if err != nil {
			return "", "", err
		}
		return sessionID, cwd, nil
	}
	return "", "", nil
}

func descendantWorkdirPIDs(processes []ports.WorkdirProcess, rootPID int) []int {
	children := map[int][]ports.WorkdirProcess{}
	for _, proc := range processes {
		children[proc.PPID] = append(children[proc.PPID], proc)
	}
	stack := append([]ports.WorkdirProcess(nil), children[rootPID]...)
	ids := []int{rootPID}
	for len(stack) > 0 {
		proc := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		stack = append(stack, children[proc.PID]...)
		ids = append(ids, proc.PID)
	}
	return ids
}

func devinSessionCWD(h ports.WorkdirHost, sessionID string) (string, error) {
	if !validDevinSessionID.MatchString(sessionID) {
		return "", errors.New("invalid devin session ID")
	}
	dbPath := ports.HomeWorkdirPath(".local/share/devin/cli", "sessions.db")
	exists, err := h.FileExists(dbPath)
	if err != nil {
		return "", fmt.Errorf("stat devin sessions db %q: %w", dbPath.String(), err)
	}
	if !exists {
		return "", nil
	}

	query := "SELECT working_directory FROM sessions WHERE id = '" + sessionID + "' AND hidden = 0" +
		" AND instr(working_directory, char(10)) = 0 AND instr(working_directory, char(13)) = 0 LIMIT 1"
	cwd, err := h.SQLiteScalar(dbPath, query)
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", nil
		}
		return "", fmt.Errorf("query devin session working directory: %w", err)
	}
	return cwd, nil
}

func parseDevinSessionAnswer(out []byte) (string, string, error) {
	text := string(out)
	if strings.HasSuffix(text, "\n") {
		text = strings.TrimSuffix(strings.TrimSuffix(text, "\n"), "\r")
	}
	if text == "" || strings.ContainsAny(text, "\r\n") {
		return "", "", errors.New("devin session answer is not exactly one line")
	}
	sessionID, cwd, ok := strings.Cut(text, "\t")
	if !ok || (sessionID == "" && cwd != "") {
		return "", "", errors.New("devin session answer is malformed")
	}
	if sessionID == "" {
		return "", "", nil
	}
	if !validDevinSessionID.MatchString(sessionID) {
		return "", "", errors.New("devin session ID is invalid")
	}
	if cwd != "" && !validPaneWorkdirPath.MatchString(cwd) {
		return "", "", errors.New("devin working directory is not a safe absolute path")
	}
	return sessionID, cwd, nil
}

// devinWorkdirLookupScript prints the Devin session whose lock belongs to
// pid or one of its descendants as "<session id>\t<working directory>". The
// only interpolation is the numeric pid; the session ID is restricted on the
// remote side before it enters the SQLite query and validated again in Go.
const devinWorkdirLookupScript = `root=%d
candidates=$(ps -eo pid=,ppid= 2>/dev/null | awk -v root="$root" '
function walk(pid,   n, i, part) {
	if (seen[pid]) {
		return
	}
	seen[pid] = 1
	candidates = candidates pid " "
	n = split(children[pid], part, " ")
	for (i = 1; i <= n; i++) {
		if (part[i] != "") {
			walk(part[i])
		}
	}
}
$1 ~ /^[0-9]+$/ && $2 ~ /^[0-9]+$/ {
	children[$2] = children[$2] " " $1
}
END {
	walk(root)
	print candidates
}')
locks="$HOME/.local/share/devin/cli/session_locks"
sid=
if [ -d "$locks" ]; then
	for lock in "$locks"/*.lock; do
		[ -f "$lock" ] || continue
		name=${lock##*/}
		candidate=${name%%.lock}
		case $candidate in
		[A-Za-z0-9]*) ;;
		*) continue ;;
		esac
		case $candidate in
		*[!A-Za-z0-9_-]*) continue ;;
		esac
		[ ${#candidate} -le 128 ] || continue
		if ! read -r lockpid <"$lock" 2>/dev/null; then
			continue
		fi
		case $lockpid in
		''|*[!0-9]*) continue ;;
		esac
		match=
		for candidatepid in $candidates; do
			if [ "$candidatepid" = "$lockpid" ]; then
				match=1
				break
			fi
		done
		[ -n "$match" ] || continue
		sid=$candidate
		break
	done
fi
cwd=
db="$HOME/.local/share/devin/cli/sessions.db"
if [ -n "$sid" ] && [ -f "$db" ] && command -v sqlite3 >/dev/null 2>&1; then
	q="SELECT working_directory FROM sessions WHERE id = '$sid' AND hidden = 0"
	q="$q AND instr(working_directory, char(10)) = 0 AND instr(working_directory, char(13)) = 0 LIMIT 1"
	cwd=$(sqlite3 -readonly "$db" "$q" </dev/null 2>/dev/null | head -n 1)
fi
printf '%%s\t%%s\n' "$sid" "$cwd"
`
