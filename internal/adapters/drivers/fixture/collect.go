//go:build panemux_fixture_agent

package fixture

import (
	"encoding/json"
	"strconv"
	"strings"

	domainagent "panemux/internal/domain/agent"
	"panemux/internal/ports"
)

// The fixture agent's sections, within its namespace. Its fake CLI writes
// one state file per running session under ~/.panemux-fixture-agent/sessions
// and one log per session under ~/.panemux-fixture-agent/logs.
const (
	fixtureSectionState = "state"
	fixtureSectionLogs  = "logs"
)

// fixtureStateScript prints each state file after "::file <name>".
const fixtureStateScript = `for f in "$HOME"/.panemux-fixture-agent/sessions/*.json; do
	[ -f "$f" ] || continue
	echo "::file ${f##*/}"
	cat "$f" 2>/dev/null
	echo
done
`

// fixtureLogsScript prints "<mtime>\t<size>\t<file name>" for each log.
const fixtureLogsScript = `for f in "$HOME"/.panemux-fixture-agent/logs/*.log; do
	[ -f "$f" ] || continue
	mtime "$f" 2>/dev/null | while read -r t s; do
		printf '%s\t%s\t%s\n' "$t" "$s" "${f##*/}"
	done
done
`

func (Driver) Sections() []ports.CollectSection {
	return []ports.CollectSection{
		{Name: fixtureSectionState, Stage: ports.StageLive, Files: true, Script: fixtureStateScript},
		{Name: fixtureSectionLogs, Stage: ports.StageStopped, Script: fixtureLogsScript},
	}
}

func (Driver) ProcessHints() []string { return []string{AgentID} }

func (Driver) NewCollection() ports.AgentCollection { return &fixtureCollected{} }

func (Driver) StateNote(input ports.StateNoteInput) string {
	if input.State == domainagent.StateUnknown {
		return "The fixture agent reported a status the dashboard does not recognize."
	}
	return ""
}

// fixtureState is one state file of the fake CLI.
type fixtureState struct {
	SessionID       string `json:"sessionId"`
	CWD             string `json:"cwd"`
	Status          string `json:"status"`
	WaitingFor      string `json:"waitingFor"`
	PID             int    `json:"pid"`
	StatusUpdatedAt int64  `json:"statusUpdatedAt"`
}

type fixtureLog struct {
	sessionID string
	modTime   int64
	size      int64
}

// fixtureStateFile is one file a collection section carried.
type fixtureStateFile struct {
	Name string
	Data []byte
}

// fixtureCollected is the fixture agent's part of one host's output.
type fixtureCollected struct {
	files  []fixtureStateFile
	logs   []fixtureLog
	states []fixtureState
}

func (c *fixtureCollected) AddRow(_, line string) {
	parts := strings.Split(line, "\t")
	if len(parts) != 3 {
		return
	}
	modTime, errTime := strconv.ParseInt(parts[0], 10, 64)
	size, errSize := strconv.ParseInt(parts[1], 10, 64)
	sessionID, ok := strings.CutSuffix(parts[2], ".log")
	if errTime != nil || errSize != nil || !ok || !validUUID.MatchString(sessionID) {
		return
	}
	c.logs = append(c.logs, fixtureLog{sessionID: sessionID, modTime: modTime, size: size})
}

func (c *fixtureCollected) AddFile(_, name string, data []byte) {
	c.files = append(c.files, fixtureStateFile{Name: name, Data: data})
}

// Prepared reads the state files, leaving out any that is not JSON or names
// no session or process: the fake CLI writes nothing else.
func (c *fixtureCollected) Prepared() ports.AgentCollection {
	p := &fixtureCollected{files: c.files, logs: c.logs}
	for _, file := range c.files {
		var st fixtureState
		if json.Unmarshal(file.Data, &st) != nil || st.PID <= 0 || !validUUID.MatchString(st.SessionID) {
			continue
		}
		p.states = append(p.states, st)
	}
	return p
}

// LiveSessions are the sessions whose state file names a running interactive
// fixture process. A status outside the fake CLI's set is unknown, not
// guessed.
func (c *fixtureCollected) LiveSessions(obs ports.HostObservation) []ports.Session {
	var sessions []ports.Session
	seen := map[string]bool{}
	for _, st := range c.states {
		proc, alive := obs.ProcessByPID[st.PID]
		if !alive || !isInteractiveFixture(proc.Command, proc.Executable, proc.Args) || seen[st.SessionID] {
			continue
		}
		seen[st.SessionID] = true
		sessions = append(sessions, ports.Session{
			SessionID: st.SessionID,
			CWD:       st.CWD,
			PID:       st.PID,
			Evidence: []domainagent.Evidence{
				{Source: domainagent.SourceProcess, Reading: domainagent.ReadingRunning},
				{
					Source: domainagent.SourceStateFile, Reading: fixtureStatusReading(st.Status), Since: st.StatusUpdatedAt,
					WaitingFor: st.WaitingFor, WaitStart: st.StatusUpdatedAt, WaitKind: st.WaitingFor,
				},
			},
		})
	}
	return sessions
}

// The statuses the fake CLI writes.
const (
	fixtureStatusBusy    = "busy"
	fixtureStatusWaiting = "waiting"
	fixtureStatusIdle    = "idle"
)

func fixtureStatusReading(status string) domainagent.Reading {
	switch status {
	case fixtureStatusBusy:
		return domainagent.ReadingBusy
	case fixtureStatusWaiting:
		return domainagent.ReadingWaiting
	case fixtureStatusIdle:
		return domainagent.ReadingIdle
	default:
		return domainagent.ReadingUnrecognized
	}
}

// StoppedSessions is empty: the fixture agent cannot be resumed, so a
// stopped session is not listed.
func (c *fixtureCollected) StoppedSessions(ports.HostObservation, []ports.Session) []ports.StoppedSession {
	return nil
}

func (c *fixtureCollected) LogVersionFor(sessionID string, current *ports.LogVersion) *ports.LogVersion {
	for _, l := range c.logs {
		if l.sessionID == sessionID && (current == nil || l.modTime > current.ModTime) {
			current = &ports.LogVersion{ModTime: l.modTime, Size: l.size}
		}
	}
	return current
}
