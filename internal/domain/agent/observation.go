package agent

import "time"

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

// AvailabilityStatus is whether panemux can use one capability of an agent
// on a host.
type AvailabilityStatus string

// Availability statuses.
const (
	Available           AvailabilityStatus = "available"
	Degraded            AvailabilityStatus = "degraded"
	Unavailable         AvailabilityStatus = "unavailable"
	AvailabilityUnknown AvailabilityStatus = "unknown"
)

// AvailabilityReason is why a capability is not simply available.
type AvailabilityReason string

// Availability reasons. Task actions report ReasonSessionInfoMissing when a
// collected task lacks the identity an action needs; ReasonAuthMissing is
// defined for the authentication stage (#348) and nothing reports it yet.
const (
	// ReasonCLIMissing: the agent's CLI is on neither PATH nor a login
	// shell's PATH, so it cannot be launched or resumed.
	ReasonCLIMissing AvailabilityReason = "cli_missing"
	// ReasonUnknownFormat: some of what the agent wrote is in a format this
	// build does not know; its sessions are listed with their state unknown.
	ReasonUnknownFormat AvailabilityReason = "unknown_format"
	// ReasonNotProbed: nothing has been found out yet.
	ReasonNotProbed AvailabilityReason = "not_probed"
	// ReasonProbeFailed: the probe did not run or did not answer.
	ReasonProbeFailed        AvailabilityReason = "probe_failed"
	ReasonAuthMissing        AvailabilityReason = "auth_missing"
	ReasonSessionInfoMissing AvailabilityReason = "session_info_missing"
)

// Availability is whether one capability of one agent can be used on a host
// (issue #373). GET /api/tasks carries it on each host (issue #376).
type Availability struct {
	Agent      ID                 `json:"agent"`
	Capability Capability         `json:"capability"`
	Status     AvailabilityStatus `json:"status"`
	Reason     AvailabilityReason `json:"reason,omitempty"`
	// Detail says what was found, bounded and without control characters.
	Detail string `json:"detail,omitempty"`
	// ObservedVersion is the agent's version as its newest session
	// recorded it. It is recorded, never checked.
	ObservedVersion string `json:"observed_version,omitempty"`
}

// UnreadableReason is why a vendor state file could not be read.
type UnreadableReason string

// The reasons a vendor session file can be unreadable. They are plain wire
// values rather than vendor-specific types so the core can carry any driver's
// diagnostic without knowing its parser.
const (
	StateFileNotJSON          = "not_json"
	StateFileInvalidPID       = "invalid_pid"
	StateFileInvalidSessionID = "invalid_session_id"

	UnreadableNotJSON          = UnreadableReason(StateFileNotJSON)
	UnreadableInvalidPID       = UnreadableReason(StateFileInvalidPID)
	UnreadableInvalidSessionID = UnreadableReason(StateFileInvalidSessionID)
)

// UnreadableStateFile is a vendor state file that could not be read
// (issue #313). It is not a task; the dashboard shows it as a diagnostic so
// the operator can compare it with what panemux reads.
type UnreadableStateFile struct {
	// Location is where PID runs, present with PID.
	Location *Location        `json:"location,omitempty"`
	File     string           `json:"file"`
	Reason   UnreadableReason `json:"reason"`
	// Detail is what was found: the JSON error, or the offending field's
	// value as written, bounded and without control characters.
	Detail string `json:"detail,omitempty"`
	// SourceName is the file's full name, which tells two files apart when
	// their bounded File is the same.
	SourceName string `json:"-"`
	// PID is the live agent process the file name (<pid>.json) names;
	// omitted when the name carries no pid.
	PID int `json:"pid,omitempty"`
}

// Task is one agent session on one host.
type Task struct {
	StatusSince *time.Time `json:"status_since,omitempty"`
	StartedAt   *time.Time `json:"started_at,omitempty"`
	// Log is the version of the session's conversation log the collection
	// saw, nil when none was collected. It is what a summary is keyed on,
	// and is not part of the API.
	Log *LogVersion `json:"-"`
	// Host is the ssh_connections key, or "" for the panemux host itself.
	Host       string `json:"host"`
	ID         string `json:"id"`
	Agent      string `json:"agent"`
	SessionID  string `json:"session_id,omitempty"`
	CWD        string `json:"cwd,omitempty"`
	State      State  `json:"state"`
	WaitingFor string `json:"waiting_for,omitempty"`
	// WaitSignature identifies the wait a task in StateWait is in, when the
	// agent recorded when it began; see waitSignature.
	WaitSignature string   `json:"wait_signature,omitempty"`
	Location      Location `json:"location"`
	PID           int      `json:"pid,omitempty"`
}

// Key is the session identity records and pane working-directory resolution
// share. A session whose ID is not yet known has no key.
func (t Task) Key() SessionKey {
	return SessionKey{Host: t.Host, Agent: ID(t.Agent), SessionID: t.SessionID}
}

// HostStatus is one host's collection outcome. Connecting means the first
// connection is still being set up and has not failed; the host's tasks
// appear on a later collection.
type HostStatus string

const (
	HostOK         HostStatus = "ok"
	HostError      HostStatus = "error"
	HostConnecting HostStatus = "connecting"
)

// HostResult is one host's outcome in a collection.
type HostResult struct {
	CollectAvailability map[ID]Availability `json:"-"`
	BoardAgents         []BoardAgent        `json:"-"`
	CollectedAt         *time.Time          `json:"collected_at,omitempty"`
	// Name is the ssh_connections key, or "" for the panemux host.
	Name   string     `json:"name"`
	Status HostStatus `json:"status"`
	Error  string     `json:"error,omitempty"`
	// UnreadableStateFiles are the host's vendor state files that could not
	// be read (issue #313). Only a full collection reports them.
	UnreadableStateFiles []UnreadableStateFile `json:"unreadable_state_files,omitempty"`
}

// BoardAgent is an agent detected from the collection's own process table.
// PID chooses the newest matching descendant without another pane exec.
type BoardAgent struct {
	Agent    ID
	Location Location
	PID      int
}

// Snapshot is one collection across every host.
type Snapshot struct {
	Hosts []HostResult `json:"hosts"`
	Tasks []Task       `json:"tasks"`
}

// Observation is one host-side immutable observation. Snapshot renders it
// for the supplied display host name without running collection again.
type Observation interface {
	Snapshot(string) (HostResult, []Task)
	CollectedAt() *time.Time
}
