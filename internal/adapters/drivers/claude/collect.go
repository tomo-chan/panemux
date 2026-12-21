package claude

import (
	"sort"
	"strconv"
	"strings"

	domainagent "panemux/internal/domain/agent"
	"panemux/internal/ports"
)

// The driver's live section is ~/.claude/sessions, one state file per running
// session, and its stopped section the conversation logs directly under
// ~/.claude/projects/*/.

// Claude Code's sections, within the "claude" namespace.
const (
	claudeSectionState       = "state"
	claudeSectionTranscripts = "transcripts"
)

func (Driver) Sections() []ports.CollectSection {
	return []ports.CollectSection{
		{Name: claudeSectionState, Stage: ports.StageLive, Files: true, Script: claudeStateScript},
		{Name: claudeSectionTranscripts, Stage: ports.StageStopped, Script: claudeTranscriptsScript},
	}
}

// claudeNpmScriptSuffix is the npm package script's fixed suffix. It has no
// spaces even when the installation path before it does, so collection can
// recognize the script in a rendered command whose exact argv is unavailable.
const claudeNpmScriptSuffix = "/@anthropic-ai/claude-code/cli.js"

func (Driver) ProcessHints() []string { return []string{AgentID, claudeNpmScriptSuffix} }

func (Driver) NewCollection() ports.AgentCollection { return &Collected{} }

func (Driver) StateNote(input ports.StateNoteInput) string {
	switch {
	case input.State == domainagent.StateRun:
		return "claude reports no detailed state; the dashboard only knows it is running."
	case input.State == domainagent.StateUnknown && input.SessionID != "":
		return "Claude Code reported a status the dashboard does not recognize."
	case input.State == domainagent.StateUnknown:
		return "The session state file under ~/.claude/sessions could not be read or has an unexpected format."
	}
	return ""
}

// claudeStateScript prints each ~/.claude/sessions/*.json after
// "::file <name>".
const claudeStateScript = `for f in "$HOME"/.claude/sessions/*.json; do
	[ -f "$f" ] || continue
	echo "::file ${f##*/}"
	cat "$f" 2>/dev/null
	echo
done
`

// claudeTranscriptsScript prints
// "<mtime>\t<file name>\t<first "cwd":"..." in it>\t<size in bytes>" for the
// conversation logs directly under ~/.claude/projects/*/ modified in the last
// 7 days, newest first, at most 100 of them. The window and the count are the
// range decided for stopped sessions (issue #252); the Go side keeps the
// stopped ones and caps them at maxStoppedTasks.
const claudeTranscriptsScript = `find "$HOME/.claude/projects" -mindepth 2 -maxdepth 2 \
	-type f -name '*.jsonl' -mtime -7 2>/dev/null |
while IFS= read -r p; do
	t=$(mtime "$p" 2>/dev/null) && echo "$t $p"
done | sort -rn | head -n 100 | while read -r t s p; do
	c=$(grep -m 1 -o '"cwd":"[^"]*"' "$p" 2>/dev/null | head -n 1)
	printf '%s\t%s\t%s\t%s\n' "$t" "${p##*/}" "$c" "$s"
done
`

// Collected is Claude Code's part of one host's output.
type Collected struct {
	StateFiles  []StateFile
	Transcripts []Transcript
	// states are StateFiles read, set by prepared.
	states []readState
}

// AddRow reads a transcripts row: the state section declares files, so its
// lines reach AddFile instead.
func (c *Collected) AddRow(_, line string) {
	if tr, ok := parseTranscriptRow(line); ok {
		c.Transcripts = append(c.Transcripts, tr)
	}
}

func (c *Collected) AddFile(_, name string, data []byte) {
	c.StateFiles = append(c.StateFiles, StateFile{Name: name, Data: data})
}

func (c *Collected) Prepared() ports.AgentCollection {
	p := &Collected{StateFiles: c.StateFiles, Transcripts: c.Transcripts}
	for _, file := range c.StateFiles {
		p.states = append(p.states, readStateFile(file))
	}
	return p
}

// LiveSessions are the sessions the state files name, and the interactive
// claude processes none of them explains.
func (c *Collected) LiveSessions(obs ports.HostObservation) []ports.Session {
	live := c.liveStateSessions(obs)
	return append(live, c.unexplainedSessions(obs, live)...)
}

// StoppedSessions are the transcripts no live session handles. A running
// session with no session ID (its state file is unreadable or missing) is
// most likely writing the newest log in its directory; that log is its own,
// not a second, stopped session.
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
	transcripts := append([]Transcript(nil), c.Transcripts...)
	sort.SliceStable(transcripts, func(i, j int) bool { return transcripts[i].ModTime > transcripts[j].ModTime })

	seen := map[string]bool{}
	var stopped []ports.StoppedSession
	for _, tr := range transcripts {
		if liveSessions[tr.SessionID] || seen[tr.SessionID] {
			continue
		}
		seen[tr.SessionID] = true
		if claimedLogs[tr.CWD] > 0 {
			claimedLogs[tr.CWD]--
			continue
		}
		stopped = append(stopped, ports.StoppedSession{
			SessionID: tr.SessionID, CWD: tr.CWD, ModTime: tr.ModTime,
		})
	}
	return stopped
}

// LogVersionFor returns a session's Transcript version from its newest
// Transcript.
func (c *Collected) LogVersionFor(sessionID string, current *ports.LogVersion) *ports.LogVersion {
	if sessionID == "" {
		return current
	}
	var newest *Transcript
	for i, tr := range c.Transcripts {
		if tr.SessionID == sessionID && (newest == nil || tr.ModTime > newest.ModTime) {
			newest = &c.Transcripts[i]
		}
	}
	if newest == nil {
		return current
	}
	return &ports.LogVersion{ModTime: newest.ModTime, Size: newest.Size}
}

// liveStateSessions are the running sessions the state files name.
func (c *Collected) liveStateSessions(obs ports.HostObservation) []ports.Session {
	bySession := map[string]ports.Session{}
	sinceMillis := map[string]int64{}

	for _, state := range c.states {
		if state.reason != "" {
			continue
		}
		st := state.st

		if !liveClaude(obs, st.PID) {
			// A leftover file: its process exited, or its pid now belongs
			// to something else. The session shows up as stopped through
			// its Transcript instead.
			continue
		}

		since := firstNonZero(st.StatusUpdatedAt, st.UpdatedAt, st.StartedAt)
		if prev, ok := sinceMillis[st.SessionID]; ok && prev >= since {
			continue
		}
		sinceMillis[st.SessionID] = since

		bySession[st.SessionID] = ports.Session{
			SessionID: st.SessionID,
			CWD:       st.CWD,
			PID:       st.PID,
			StartedAt: st.StartedAt,
			Evidence: []domainagent.Evidence{
				{Source: domainagent.SourceProcess, Reading: domainagent.ReadingRunning},
				{
					Source: domainagent.SourceStateFile, Reading: claudeStatusReading(st.Status), Since: since,
					// statusUpdatedAt is when the status became waiting; updatedAt
					// and startedAt are not, so they do not stand in for it.
					WaitingFor: st.WaitingFor, WaitStart: st.StatusUpdatedAt, WaitKind: st.WaitingFor,
				},
			},
		}
	}

	sessions := make([]ports.Session, 0, len(bySession))
	for _, session := range bySession {
		sessions = append(sessions, session)
	}
	return sessions
}

// StateFileProblems are the state files that could not be read, unless
// the pid in the file's name (Claude Code names it <pid>.json) is no longer
// a claude process, which makes the file a leftover. A file whose name
// carries no pid cannot be checked and is kept.
func (c *Collected) StateFileProblems(obs ports.HostObservation) []ports.StateFileProblem {
	var files []ports.StateFileProblem
	for _, state := range c.states {
		if state.reason == "" {
			continue
		}
		file := ports.StateFileProblem{
			Name:   state.name,
			Reason: stateFileProblemReason(state.reason),
			Detail: state.detail,
		}
		if pid, ok := stateFilePID(state.name); ok {
			if !liveClaude(obs, pid) {
				continue
			}
			file.PID = pid
		}
		files = append(files, file)
	}
	//mutation:exempt[CONDITIONALS_BOUNDARY] equivalent — names in one directory are unique, so no two compare equal
	sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })
	return files
}

// unexplainedSessions are running interactive claude processes that no
// readable state file names, by its content or by its file name. Without
// them, a Claude Code release that moved, stopped writing or changed
// ~/.claude/sessions would show every running agent as stopped.
func (c *Collected) unexplainedSessions(obs ports.HostObservation, known []ports.Session) []ports.Session {
	explained := map[int]bool{}
	for _, session := range known {
		explained[session.PID] = true
	}
	for _, state := range c.states {
		if state.reason != "" {
			continue
		}
		explained[state.st.PID] = true
		if pid, ok := stateFilePID(state.name); ok {
			explained[pid] = true
		}
	}

	var sessions []ports.Session
	for _, p := range obs.Processes {
		if explained[p.PID] || !IsInteractiveClaude(p.Command, p.Executable, p.Args) {
			continue
		}
		sessions = append(sessions, ports.Session{
			CWD: obs.ProcessCWDs[p.PID],
			PID: p.PID,
			Evidence: []domainagent.Evidence{
				{Source: domainagent.SourceProcess, Reading: domainagent.ReadingRunning},
			},
		})
	}
	return sessions
}

func liveClaude(obs ports.HostObservation, pid int) bool {
	proc, alive := obs.ProcessByPID[pid]
	return alive && IsClaudeProcess(proc.Command, proc.Executable, proc.Args)
}

// stateFilePID reads the pid out of a state file named <pid>.json.
func stateFilePID(name string) (int, bool) {
	digits, ok := strings.CutSuffix(name, ".json")
	if !ok {
		return 0, false
	}
	pid, err := strconv.Atoi(digits)
	if err != nil || pid <= 0 {
		return 0, false
	}
	return pid, true
}

type StateFile struct {
	Name string
	Data []byte
}

type Transcript struct {
	SessionID string
	CWD       string
	ModTime   int64
	// Size is the log's size in bytes, 0 when the host did not report one.
	// With ModTime it tells whether the log changed since it was summarized.
	Size int64
}

func parseTranscriptRow(line string) (Transcript, bool) {
	parts := strings.SplitN(line, "\t", 4)
	if len(parts) < 2 {
		return Transcript{}, false
	}
	modTime, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return Transcript{}, false
	}
	sessionID, ok := strings.CutSuffix(parts[1], ".jsonl")
	if !ok || !validClaudeSessionID.MatchString(sessionID) {
		return Transcript{}, false
	}
	tr := Transcript{ModTime: modTime, SessionID: sessionID}
	if len(parts) >= 3 {
		tr.CWD = transcriptCWD(parts[2])
	}
	// The cwd fragment is JSON, whose strings never hold a literal tab, so
	// a fourth field is always the size.
	if len(parts) == 4 {
		//mutation:exempt[CONDITIONALS_BOUNDARY] equivalent — a size of 0 is stored as 0 either way
		if size, err := strconv.ParseInt(parts[3], 10, 64); err == nil && size > 0 {
			tr.Size = size
		}
	}
	return tr, true
}

// InspectFormats reports the live sessions' state files in a format this
// build does not know: one that cannot be read (counted by its reason,
// unless it is a leftover of a process that is gone), and one whose status
// is not one claudeStatusReading knows. A missing status is read as an older
// Claude Code's, not a new format. The versions are the live sessions'.
func (c *Collected) InspectFormats(obs ports.HostObservation) ports.FormatFacts {
	var facts ports.FormatFacts
	for _, state := range c.states {
		if state.reason != "" {
			if pid, ok := stateFilePID(state.name); ok && !liveClaude(obs, pid) {
				continue
			}
			facts.Observations = append(facts.Observations, ports.FormatObservation{
				Kind: stateFileProblemReason(state.reason), Example: state.name + ": " + state.detail,
			})
			continue
		}
		st := state.st
		if !liveClaude(obs, st.PID) {
			continue
		}
		if st.Status != "" && claudeStatusReading(st.Status) == domainagent.ReadingUnrecognized {
			facts.Observations = append(facts.Observations, ports.FormatObservation{
				Kind: ports.FormatUnknownStatus, Example: "status " + strconv.Quote(st.Status),
			})
		}
		facts.Versions = append(facts.Versions, ports.FormatVersion{
			Version: st.Version, At: firstNonZero(st.StatusUpdatedAt, st.UpdatedAt, st.StartedAt),
		})
	}
	return facts
}

// The statuses a Claude Code state file reports.
const (
	claudeStatusBusy    = "busy"
	claudeStatusWaiting = "waiting"
	claudeStatusIdle    = "idle"
)

func claudeStatusReading(status string) domainagent.Reading {
	switch status {
	case claudeStatusBusy:
		return domainagent.ReadingBusy
	case claudeStatusWaiting:
		return domainagent.ReadingWaiting
	case claudeStatusIdle:
		return domainagent.ReadingIdle
	default:
		return domainagent.ReadingUnrecognized
	}
}
