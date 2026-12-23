package app

import (
	"bytes"
	"encoding/hex"
	"slices"
	"strings"

	agydriver "panemux/internal/adapters/drivers/agy"
	claudedriver "panemux/internal/adapters/drivers/claude"
	codexdriver "panemux/internal/adapters/drivers/codex"
	devindriver "panemux/internal/adapters/drivers/devin"
	"panemux/internal/agent"
	"panemux/internal/ports"
)

// The task-core fixtures still write Claude, Codex and Devin CLI sessions in
// the shape the drivers return. These aliases are test compatibility
// scaffolding while the rest of the fixture harness moves to ports values.
type claudeCollected = claudedriver.Collected
type transcript = claudedriver.Transcript
type stateFile = claudedriver.StateFile

type codexCollected = codexdriver.Collected
type codexOpenRollout = codexdriver.OpenRollout
type codexRollout = codexdriver.Rollout
type codexTurn = codexdriver.Turn
type codexPermission = codexdriver.Permission

type agyCollected = agydriver.Collected

type devinCollected = devindriver.Collected
type devinLock = devindriver.Lock
type devinSession = devindriver.Session

const (
	claudeStatusBusy    = "busy"
	claudeStatusWaiting = "waiting"
	claudeStatusIdle    = "idle"

	codexOriginatorTUI        = "codex-tui"
	codexWaitingForQuestion   = "a question from codex"
	codexWaitingForPermission = "a permission request from codex"
)

func joinLines(lines ...string) []byte {
	return []byte(strings.Join(lines, "\n") + "\n")
}

func hexArgv(args ...string) string {
	var encoded bytes.Buffer
	for _, arg := range args {
		encoded.WriteString(arg)
		encoded.WriteByte(0)
	}
	return hex.EncodeToString(encoded.Bytes())
}

// fixtureRaw is one host's collection written as tests write it: the common
// sections and every adapter's sections side by side. snapshot hands each
// adapter its own part.
type fixtureRaw struct {
	ProcessCWDs map[int]string
	PaneIDs     map[int]string
	CodexAges   map[int]int64
	// CodexPermissions is the codex/permission records, by session ID.
	CodexPermissions map[string]codexPermission
	StateFiles       []stateFile
	Processes        []process
	TmuxPanes        []tmuxPane
	Transcripts      []transcript
	// AgyOpenRows and AgyConversationRows are complete agy/open and
	// agy/conversations lines; the driver owns their field order.
	AgyOpenRows         []string
	AgyConversationRows []string
	CodexOpen           []codexOpenRollout
	CodexRollouts       []codexRollout
	DevinLocks          []devinLock
	DevinSessions       []devinSession
	Now                 int64
}

func (f fixtureRaw) snapshot() rawSnapshot {
	collectedAgy := &agyCollected{}
	for _, line := range f.AgyOpenRows {
		collectedAgy.AddRow("open", line)
	}
	for _, line := range f.AgyConversationRows {
		collectedAgy.AddRow("conversations", line)
	}
	return rawSnapshot{
		ProcessCWDs: f.ProcessCWDs,
		PaneIDs:     f.PaneIDs,
		Processes:   f.Processes,
		TmuxPanes:   f.TmuxPanes,
		Now:         f.Now,
		Agents: map[agent.ID]ports.AgentCollection{
			agent.ID("agy"): collectedAgy,
			agent.Claude:    &claudeCollected{StateFiles: f.StateFiles, Transcripts: f.Transcripts},
			agent.Codex: &codexCollected{
				Ages: f.CodexAges, Open: f.CodexOpen, Rollouts: f.CodexRollouts, Permissions: f.CodexPermissions,
			},
			agent.Devin: &devinCollected{Locks: f.DevinLocks, Sessions: f.DevinSessions},
		},
	}
}

// claudeOf, codexOf and devinOf are the adapters' parts of a parsed snapshot.
func agyOf(raw rawSnapshot) *agyCollected       { return raw.Agents[agent.ID("agy")].(*agyCollected) }
func claudeOf(raw rawSnapshot) *claudeCollected { return raw.Agents[agent.Claude].(*claudeCollected) }
func codexOf(raw rawSnapshot) *codexCollected   { return raw.Agents[agent.Codex].(*codexCollected) }
func devinOf(raw rawSnapshot) *devinCollected   { return raw.Agents[agent.Devin].(*devinCollected) }

// fullOutput is joinLines with every section of the full collection the
// lines leave out added, empty, before "::end": a fixture names only the
// sections it is about.
func fullOutput(lines ...string) []byte {
	end := slices.Index(lines, "::end")
	if end < 0 {
		return joinLines(lines...)
	}
	present := map[string]bool{}
	for _, line := range lines[:end] {
		if name, ok := strings.CutPrefix(line, "::section "); ok {
			present[name] = true
		}
	}
	out := slices.Clone(lines[:end])
	for _, name := range collectPlan.full.sections {
		if !present[name] {
			out = append(out, "::section "+name)
		}
	}
	return joinLines(append(out, lines[end:]...)...)
}
