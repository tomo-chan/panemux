// Package ports carries the plain values and interfaces between panemux's
// application core and the adapters that integrate one coding agent. It is
// deliberately small: the core owns composition, task assembly, state
// reduction and scheduling, while an adapter owns only how its agent is
// observed, started and asked for a summary.
package ports

import domainagent "panemux/internal/domain/agent"

// CollectionDriver is an agent's part of host collection: the fixed script
// sections that read what the agent writes, and the parser that reads their
// rows. Launch, resume and summary are separate capability interfaces so the
// core can compose each pipeline independently.
type CollectionDriver interface {
	// Sections are the driver's sections, named without its namespace.
	Sections() []CollectSection
	// ProcessHints are lower-case path-component words, or slash-led literal
	// command path fragments for script paths that may themselves contain
	// spaces. At least one must select every process the agent's task rule
	// lists. A hint only widens the host's probe set; the task rule decides
	// the process.
	ProcessHints() []string
	// NewCollection is an empty part for one host's output.
	NewCollection() AgentCollection
	// StateNote is a fixed text on what a state means for the agent, ""
	// when there is nothing to say.
	StateNote(StateNoteInput) string
}

// AgentCollection is one agent's part of one host's output. The collection
// parser feeds rows and files to it; once prepared, it reads them as agent
// sessions without knowing how tasks are assembled.
type AgentCollection interface {
	// AddRow reads one row of section, a section name without namespace.
	AddRow(section, line string)
	// AddFile reads one file of a section that declares files.
	AddFile(section, name string, data []byte)
	// Prepared is the part ready to read sessions from; it does not change
	// the part it is called on.
	Prepared() AgentCollection
	// LiveSessions are the agent's running sessions.
	LiveSessions(HostObservation) []Session
	// StoppedSessions are the agent's logs no live session handles, newest
	// first and each session once. live is the agent's own live sessions.
	StoppedSessions(HostObservation, []Session) []StoppedSession
	// LogVersionFor is the version of the log a session's summary reads,
	// when the stopped sections report one. current is the version the live
	// observation already carried; returning it leaves it unchanged.
	LogVersionFor(sessionID string, current *LogVersion) *LogVersion
}

// StateFileDiagnostics is an optional collection capability reporting the
// session files an agent could not read.
type StateFileDiagnostics interface {
	StateFileProblems(HostObservation) []StateFileProblem
}

// FormatDiagnostics is an optional collection capability reporting what an
// agent wrote in a format this build does not know.
type FormatDiagnostics interface {
	InspectFormats(HostObservation) FormatFacts
}

// CollectStage says which collection runs a section belongs to.
type CollectStage int

const (
	// StageLive sections find the running sessions; both runs have them.
	StageLive CollectStage = iota
	// StageStopped sections list the logs stopped sessions are found from;
	// only the full collection has them.
	StageStopped
)

// CollectSection is one fixed section of a collection script.
type CollectSection struct {
	// Name is the section's name within its agent's namespace.
	Name string
	// Script prints the section's rows. The composer prints its "::section"
	// line and ends the fragment with a newline when the script does not;
	// the script must not print directives other than "::file", and that
	// only when Files is set.
	Script string
	Stage  CollectStage
	// Files is whether the section is a list of "::file <name>" blocks.
	Files bool
}

// Process is one process of the host's own user. Executable is the host's
// report used to recognize the program, empty when the host did not report it:
// on Linux the resolved /proc/<pid>/exe path with its " (deleted)" suffix
// removed, on macOS argv[0] as `ps -o comm=` prints it. It is process-controlled
// data, never a trusted source for choosing a file to read or a program to run.
// Args is the exact argv when the host reports it (Linux /proc/<pid>/cmdline),
// empty otherwise; Args[0] is argv[0].
type Process struct {
	Command    string
	Executable string
	Args       []string
	PID        int
	PPID       int
}

// HostObservation is what one host collection observed before any agent
// interpreted it. Now is Unix seconds on the host's own clock.
type HostObservation struct {
	Host         string
	ProcessCWDs  map[int]string
	ProcessByPID map[int]Process
	Processes    []Process
	Now          int64
}

// LocationKind says where an agent process runs.
type LocationKind string

// Where an agent runs. Only a tmux session can be attached to from a pane.
const (
	LocationTmux    LocationKind = "tmux"
	LocationOutside LocationKind = "outside"
	LocationNone    LocationKind = "none"
	// LocationDaemon is a session run by a vendor's shared daemon, which no
	// pane can be told to show.
	LocationDaemon LocationKind = "daemon"
)

// Location is where an agent process runs on its host.
type Location struct {
	Kind        LocationKind `json:"kind"`
	TmuxSession string       `json:"tmux_session,omitempty"`
	// PaneID is the pane an agent outside tmux was started from. It is only
	// a claim until the browser matches it with the panes it knows.
	PaneID string `json:"pane_id,omitempty"`
	// Attachable reports whether a tmux / ssh_tmux pane can attach to
	// TmuxSession.
	Attachable bool `json:"attachable"`
}

// Session is one running agent session as its driver read it. SessionID and
// PID are the material the caller uses for the session's public ID; StartedAt
// is Unix milliseconds on the host's clock, zero when unknown. Location is
// zero for an ordinary process-bound session; the caller resolves it from
// PID. A driver sets it only for a vendor-specific arrangement such as a
// daemon.
// Evidence is the observation internal/domain/agent's Reduce decides the
// state from.
type Session struct {
	SessionID string
	CWD       string
	Location  Location
	Log       *LogVersion
	Evidence  []domainagent.Evidence
	StartedAt int64
	PID       int
}

// StoppedSession is one conversation log that may be listed as a stopped
// session. ModTime is the log's modification time in Unix seconds on the
// host's clock.
type StoppedSession struct {
	SessionID string
	CWD       string
	ModTime   int64
}

// LogVersion is one state of a conversation log, as collection saw it: its
// modification time on the host's clock (Unix seconds), its size or another
// monotonic progress counter, and an agent-specific stream marker. A log
// that has not changed keeps all three, so a summary made from it is still
// current.
type LogVersion struct {
	// File is a validated vendor stream marker, never a caller-supplied path.
	File    string
	ModTime int64
	Size    int64
}

// StateNoteInput is what a driver may inspect to explain a session's state.
// The state itself is always the domain reducer's result.
type StateNoteInput struct {
	State     domainagent.State
	SessionID string
	Location  Location
}

// The reasons a vendor session file can be unreadable. They are plain wire
// values rather than vendor-specific types so the core can carry any driver's
// diagnostic without knowing its parser.
const (
	StateFileNotJSON          = "not_json"
	StateFileInvalidPID       = "invalid_pid"
	StateFileInvalidSessionID = "invalid_session_id"
)

// StateFileProblem is one vendor session file that could not be read. Name
// and Detail are still host-supplied text; the caller bounds and sanitizes
// them before they reach a log or API. PID is the live process the file
// names, zero when the file name carries none.
type StateFileProblem struct {
	Name   string
	Reason string
	Detail string
	PID    int
}

// The kinds of unknown format a driver may report.
const (
	FormatUnknownStatus = "unknown_status"
	FormatUnknownEvent  = "unknown_event"
	FormatMalformedRow  = "malformed_row"
)

// FormatObservation is one thing a driver found in a format this build does
// not know. Example illustrates it and need not be unique.
type FormatObservation struct {
	Kind    string
	Example string
}

// FormatVersion is one version an agent recorded in a session written at At
// (in the units that agent's rows use; larger is newer).
type FormatVersion struct {
	Version string
	At      int64
}

// FormatFacts are what one host's collection found of an agent's format:
// the unknown observations in the order the driver found them, and the
// versions the agent recorded.
type FormatFacts struct {
	Observations []FormatObservation
	Versions     []FormatVersion
}
