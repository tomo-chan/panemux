package devin

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"panemux/internal/agent"
	domainagent "panemux/internal/domain/agent"
	"panemux/internal/ports"
)

// Devin tasks. Devin CLI writes one lock file per running session under
// ~/.local/share/devin/cli/session_locks, naming the session and holding the
// PID of either the interactive devin process or its `devin acp` child. Its
// sessions.db records the working directory and the creation and activity
// times in Unix seconds. It records no authoritative turn state (issue
// #301), so a live Devin session is reported as running and never guessed
// busy, waiting or idle. Checked against devin 3000.17.20.

// Driver's live collection section is the session locks joined with their
// sessions.db rows, and its stopped section the database's recent visible
// sessions.

// Devin CLI's sections, within the "devin" namespace.
const (
	devinSectionLocks    = "locks"
	devinSectionSessions = "sessions"
)

// validDevinSessionID is the session-ID shape Devin CLI uses for its lock
// file names. It matches internal/session's own validDevinSessionID: one is
// checked on the local host and one in collection output, and neither package
// imports the other for it.
var validDevinSessionID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,127}$`)

func (Driver) Sections() []ports.CollectSection {
	return []ports.CollectSection{
		{Name: devinSectionLocks, Stage: ports.StageLive, Script: devinLocksScript},
		{Name: devinSectionSessions, Stage: ports.StageStopped, Script: devinSessionsScript},
	}
}

func (Driver) ProcessHints() []string { return []string{string(agent.Devin)} }

func (Driver) NewCollection() ports.AgentCollection { return &Collected{} }

func (Driver) StateNote(input ports.StateNoteInput) string {
	if input.State == domainagent.StateRun {
		return "Devin CLI reports no detailed turn state; the dashboard only knows it is running."
	}
	return ""
}

// devinLocksScript prints pid, session ID, created_at, last_activity_at,
// maximum message created_at, maximum message row_id, main_chain_id and
// working directory, tab-separated in that order, for every valid lock under
// ~/.local/share/devin/cli/session_locks. The
// session ID is validated in the shell before it enters the SQLite query;
// sqlite3 reads the database read-only, and a missing database, sqlite3 or
// row leaves the metadata fields empty.
const devinLocksScript = `db="$HOME/.local/share/devin/cli/sessions.db"
tab=$(printf '\t')
for lock in "$HOME/.local/share/devin/cli/session_locks"/*.lock; do
	[ -f "$lock" ] || continue
	sid=${lock##*/}
	sid=${sid%.lock}
	case $sid in
	[A-Za-z0-9]*) ;;
	*) continue ;;
	esac
	case $sid in
	*[!A-Za-z0-9_-]*) continue ;;
	esac
	[ ${#sid} -le 128 ] || continue
	if ! pid=$(cat "$lock" 2>/dev/null); then
		continue
	fi
	case $pid in
	''|*[!0-9]*) continue ;;
	esac
	created=
	activity=
	cwd=
	max_created=
	max_row=
	main_chain=
	if [ -f "$db" ]; then
		q="SELECT coalesce(s.created_at, 0) || char(9) || ` +
	`coalesce(s.last_activity_at, 0) || char(9) || ` +
	`coalesce((SELECT max(m.created_at) FROM message_nodes m WHERE m.session_id = s.id), 0) || char(9) || ` +
	`coalesce((SELECT max(m.row_id) FROM message_nodes m WHERE m.session_id = s.id), 0) || char(9) || ` +
	`coalesce(s.main_chain_id, 0) || char(9) || ` +
	`replace(replace(coalesce(s.working_directory, ''), char(10), ''), char(13), '') ` +
	`FROM sessions s WHERE s.id = '$sid' AND s.hidden = 0 LIMIT 1"
		row=$(sqlite3 -readonly "$db" "$q" </dev/null 2>/dev/null | head -n 1)
		case $row in
		*"$tab"*"$tab"*"$tab"*"$tab"*"$tab"*)
			created=${row%%"$tab"*}
			rest=${row#*"$tab"}
			activity=${rest%%"$tab"*}
			rest=${rest#*"$tab"}
			max_created=${rest%%"$tab"*}
			rest=${rest#*"$tab"}
			max_row=${rest%%"$tab"*}
			rest=${rest#*"$tab"}
			main_chain=${rest%%"$tab"*}
			cwd=${rest#*"$tab"}
			;;
		esac
	fi
	printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' \
		"$pid" "$sid" "$created" "$activity" "$max_created" "$max_row" "$main_chain" "$cwd"
done
`

// devinSessionsScript prints last_activity_at, session ID, created_at,
// maximum message created_at, maximum message row_id, main_chain_id and
// working directory, tab-separated in that order, for the
// visible sessions of the last seven days, newest first, at most 100 of
// them. The window and count are the range decided for stopped sessions
// (issue #252); the Go side keeps the stopped ones and caps them at
// maxStoppedTasks.
const devinSessionsScript = `db="$HOME/.local/share/devin/cli/sessions.db"
if [ -f "$db" ]; then
	q="SELECT coalesce(s.last_activity_at, 0) || char(9) || s.id || char(9) || ` +
	`coalesce(s.created_at, 0) || char(9) || ` +
	`coalesce((SELECT max(m.created_at) FROM message_nodes m WHERE m.session_id = s.id), 0) || char(9) || ` +
	`coalesce((SELECT max(m.row_id) FROM message_nodes m WHERE m.session_id = s.id), 0) || char(9) || ` +
	`coalesce(s.main_chain_id, 0) || char(9) || ` +
	`replace(replace(coalesce(s.working_directory, ''), char(10), ''), char(13), '') ` +
	`FROM sessions s WHERE s.hidden = 0 AND s.last_activity_at >= (strftime('%s', 'now') - 604800) ` +
	`ORDER BY s.last_activity_at DESC LIMIT 100"
	sqlite3 -readonly "$db" "$q" </dev/null 2>/dev/null
fi
`

// Lock is one session lock, joined with what sessions.db records of
// the session. Times are Unix seconds on the host's clock.
type Lock struct {
	SessionID           string
	CWD                 string
	CreatedAt           int64
	LastActivityAt      int64
	MaxMessageCreatedAt int64
	MaxMessageRowID     int64
	MainChainID         int64
	PID                 int
}

// Session is one row of Devin CLI's sessions table. Times are Unix
// seconds on the host's clock.
type Session struct {
	SessionID           string
	CWD                 string
	CreatedAt           int64
	LastActivityAt      int64
	MaxMessageCreatedAt int64
	MaxMessageRowID     int64
	MainChainID         int64
}

// Collected is Devin CLI's part of one host's output.
type Collected struct {
	Locks    []Lock
	Sessions []Session
}

func (c *Collected) AddRow(section, line string) {
	switch section {
	case devinSectionLocks:
		if lock, ok := parseDevinLockRow(line); ok {
			c.Locks = append(c.Locks, lock)
		}
	case devinSectionSessions:
		if session, ok := parseDevinSessionRow(line); ok {
			c.Sessions = append(c.Sessions, session)
		}
	}
}

// AddFile is never called: no devin section declares files.
//
//coverage:exempt the parser calls AddFile only for a section that declares files, and none of devin's does
func (c *Collected) AddFile(string, string, []byte) {}

func parseDevinLockRow(line string) (Lock, bool) {
	parts := strings.SplitN(line, "\t", 8)
	if len(parts) != 8 {
		return Lock{}, false
	}
	pid, err := strconv.Atoi(parts[0])
	if err != nil || pid <= 0 || !validDevinSessionID.MatchString(parts[1]) {
		return Lock{}, false
	}
	numbers := make([]int64, 5)
	for i, field := range parts[2:7] {
		value, ok := parseDevinOptionalNumber(field)
		if !ok {
			return Lock{}, false
		}
		numbers[i] = value
	}
	return Lock{
		PID: pid, SessionID: parts[1], CreatedAt: numbers[0], LastActivityAt: numbers[1],
		MaxMessageCreatedAt: numbers[2], MaxMessageRowID: numbers[3], MainChainID: numbers[4], CWD: parts[7],
	}, true
}

func parseDevinSessionRow(line string) (Session, bool) {
	parts := strings.SplitN(line, "\t", 7)
	if len(parts) != 7 || !validDevinSessionID.MatchString(parts[1]) {
		return Session{}, false
	}
	numbers := make([]int64, 5)
	for i, field := range []string{parts[0], parts[2], parts[3], parts[4], parts[5]} {
		value, ok := parseDevinRequiredNumber(field)
		if !ok {
			return Session{}, false
		}
		numbers[i] = value
	}
	return Session{
		SessionID: parts[1], CreatedAt: numbers[1], LastActivityAt: numbers[0],
		MaxMessageCreatedAt: numbers[2], MaxMessageRowID: numbers[3], MainChainID: numbers[4], CWD: parts[6],
	}, true
}

// parseDevinOptionalNumber reads a lock row's optional metadata number; the
// lock still names its session when the database has no row for it.
func parseDevinOptionalNumber(field string) (int64, bool) {
	if field == "" {
		return 0, true
	}
	return parseDevinRequiredNumber(field)
}

// parseDevinRequiredNumber reads a sessions row's non-negative number. The
// query coalesces every numeric column to 0, so an empty field is not a row
// it prints.
func parseDevinRequiredNumber(field string) (int64, bool) {
	value, err := strconv.ParseInt(field, 10, 64)
	if err != nil || value < 0 {
		return 0, false
	}
	return value, true
}

// Prepared orders both kinds of rows newest first, so the first row of a
// session is its newest one. It does not change the part it is called on.
func (c *Collected) Prepared() ports.AgentCollection {
	p := &Collected{
		Locks:    append([]Lock(nil), c.Locks...),
		Sessions: append([]Session(nil), c.Sessions...),
	}
	sort.SliceStable(p.Locks, func(i, j int) bool {
		return devinLockActivity(p.Locks[i]) > devinLockActivity(p.Locks[j])
	})
	sort.SliceStable(p.Sessions, func(i, j int) bool {
		return p.Sessions[i].LastActivityAt > p.Sessions[j].LastActivityAt
	})
	return p
}

func devinLockActivity(lock Lock) int64 {
	return firstNonZero(lock.LastActivityAt, lock.CreatedAt)
}

// LiveSessions are the interactive devin processes. A lock recording the
// process's PID or one of its descendants' (`devin acp` on devin 3000.17.20)
// names its session; a process no lock explains is still listed by pid.
func (c *Collected) LiveSessions(obs ports.HostObservation) []ports.Session {
	matched := map[string]liveSession{}
	var unexplained []ports.Session
	for _, p := range obs.Processes {
		if !agent.IsInteractiveDevin(p.Command, p.Executable, p.Args) {
			continue
		}
		lock, ok := c.lockForPIDs(devinDescendantPIDs(obs.Processes, p.PID))
		if !ok {
			unexplained = append(unexplained, unexplainedDevinSession(obs, p))
			continue
		}
		session := devinSessionForLock(obs, p, lock)
		candidate := liveSession{session: session, lock: lock}
		if previous, exists := matched[lock.SessionID]; !exists || devinLockNewer(lock, previous.lock) {
			matched[lock.SessionID] = candidate
		}
	}

	sessions := make([]ports.Session, 0, len(matched)+len(unexplained))
	for _, candidate := range matched {
		sessions = append(sessions, candidate.session)
	}
	return append(sessions, unexplained...)
}

type liveSession struct {
	session ports.Session
	lock    Lock
}

// devinLockNewer is a deterministic choice between two locks of one
// session: newest activity, then the smaller PID (the parent before its
// `devin acp` child).
func devinLockNewer(lock, other Lock) bool {
	activity, otherActivity := devinLockActivity(lock), devinLockActivity(other)
	if activity != otherActivity {
		return activity > otherActivity
	}
	return lock.PID < other.PID
}

func (c *Collected) lockForPIDs(pids map[int]bool) (Lock, bool) {
	var best Lock
	found := false
	for _, lock := range c.Locks {
		if !pids[lock.PID] {
			continue
		}
		if !found || devinLockNewer(lock, best) {
			best = lock
			found = true
		}
	}
	return best, found
}

// devinDescendantPIDs is root and every PID below it in the process table.
// The seen set both ends a cycle in a malformed table and walks every branch.
func devinDescendantPIDs(processes []ports.Process, root int) map[int]bool {
	children := map[int][]int{}
	for _, p := range processes {
		children[p.PPID] = append(children[p.PPID], p.PID)
	}
	pids := map[int]bool{root: true}
	queue := []int{root}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		for _, child := range children[current] {
			if pids[child] {
				continue
			}
			pids[child] = true
			queue = append(queue, child)
		}
	}
	return pids
}

func devinSessionForLock(obs ports.HostObservation, p ports.Process, lock Lock) ports.Session {
	cwd := lock.CWD
	if cwd == "" {
		cwd = obs.ProcessCWDs[p.PID]
	}
	sinceMillis := firstNonZero(lock.LastActivityAt, lock.CreatedAt) * 1000
	return ports.Session{
		SessionID: lock.SessionID,
		CWD:       cwd,
		Log:       devinLogVersion(lock.LastActivityAt, lock.MaxMessageCreatedAt, lock.MaxMessageRowID, lock.MainChainID),
		StartedAt: lock.CreatedAt * 1000,
		PID:       p.PID,
		Evidence: []domainagent.Evidence{
			{Source: domainagent.SourceProcess, Reading: domainagent.ReadingRunning},
			{Source: domainagent.SourceStateFile, Reading: domainagent.ReadingNoSession, Since: sinceMillis},
		},
	}
}

func unexplainedDevinSession(obs ports.HostObservation, p ports.Process) ports.Session {
	return ports.Session{
		CWD: obs.ProcessCWDs[p.PID],
		PID: p.PID,
		Evidence: []domainagent.Evidence{
			{Source: domainagent.SourceProcess, Reading: domainagent.ReadingRunning},
			{Source: domainagent.SourceStateFile, Reading: domainagent.ReadingNoSession},
		},
	}
}

// StoppedSessions are the sessions no live session handles. A running
// session with no session ID (no lock explained it) is most likely writing
// the newest session row in its directory; that row is its own, not a
// second, stopped session.
func (c *Collected) StoppedSessions(_ ports.HostObservation, live []ports.Session) []ports.StoppedSession {
	liveSessions := map[string]bool{}
	claimedLogs := map[string]int{}
	for _, session := range live {
		switch {
		case session.SessionID != "":
			liveSessions[session.SessionID] = true
		case session.PID > 0 && session.CWD != "":
			claimedLogs[session.CWD]++
		}
	}

	seen := map[string]bool{}
	var stopped []ports.StoppedSession
	for _, session := range c.Sessions {
		if liveSessions[session.SessionID] || seen[session.SessionID] {
			continue
		}
		seen[session.SessionID] = true
		if claimedLogs[session.CWD] > 0 {
			claimedLogs[session.CWD]--
			continue
		}
		stopped = append(stopped, ports.StoppedSession{
			SessionID: session.SessionID, CWD: session.CWD, ModTime: session.LastActivityAt,
		})
	}
	return stopped
}

// devinLogVersion is the fingerprint of the transcript behind one Devin
// session row: its newest activity or message time, the newest message row,
// and the current main-chain head. A moved chain head is part of the identity
// because a revert can leave max(row_id) unchanged while changing the chain.
func devinLogVersion(lastActivityAt, maxMessageCreatedAt, maxMessageRowID, mainChainID int64) *ports.LogVersion {
	modTime := lastActivityAt
	if maxMessageCreatedAt > modTime {
		modTime = maxMessageCreatedAt
	}
	version := ports.LogVersion{ModTime: modTime, Size: maxMessageRowID}
	if mainChainID > 0 {
		version.File = fmt.Sprintf("chain:%d", mainChainID)
	}
	if version.ModTime > 0 || version.Size > 0 || version.File != "" {
		return &version
	}
	return nil
}

// LogVersionFor returns a stopped session's log version from the newest
// sessions row of its session. A live session's own lock metadata wins when
// it already carries a fingerprint, since the lock section is the live
// observation.
func (c *Collected) LogVersionFor(sessionID string, current *ports.LogVersion) *ports.LogVersion {
	if sessionID == "" || current != nil {
		return current
	}
	var newest *Session
	for i := range c.Sessions {
		session := &c.Sessions[i]
		if session.SessionID == sessionID && (newest == nil || session.LastActivityAt > newest.LastActivityAt) {
			newest = session
		}
	}
	if newest == nil {
		return nil
	}
	return devinLogVersion(
		newest.LastActivityAt, newest.MaxMessageCreatedAt, newest.MaxMessageRowID, newest.MainChainID)
}
