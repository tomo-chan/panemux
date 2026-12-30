// Package agent is the agent domain: the six states an agent session can be
// in, the evidence they are decided from, and Reduce, the one place that
// decides them. It does no I/O and imports nothing outside the standard
// library: the vendor drivers read files and processes into Evidence, and
// this package alone turns evidence into a state.
//
// See docs/backend/tasks/collection.md#how-a-state-is-decided.
package agent

// State is an agent session's state: its column on the dashboard.
type State string

// The states. Only a running process yields busy, wait, idle or run; stop
// means no process is handling the session, which covers a host reboot, a
// crash and a normal exit alike. There is no "done": whether a session's work
// is finished cannot be read off a process (issue #252).
const (
	StateBusy    State = "busy"
	StateWait    State = "wait"
	StateIdle    State = "idle"
	StateRun     State = "run"
	StateUnknown State = "unknown"
	StateStop    State = "stop"
)

// StateFromWire decodes a state another panemux process already decided and
// transported. It is not a decision path: Reduce remains the only place that
// decides a state from evidence.
func StateFromWire(state string) State { return State(state) }

// Key names one agent session: the host it runs on ("" for the panemux host),
// the vendor's registry ID and the vendor's session ID ("" while the vendor
// has not picked one). The same session ID on two hosts is two sessions.
type Key struct {
	Host      string
	Vendor    string
	SessionID string
}

// Agent is one agent session as its evidence decides it. Since is when the
// state began on the host's own clock (Unix milliseconds, 0 when not known).
// WaitingFor and WaitID are set only in StateWait; WaitID is empty when the
// vendor recorded no start for the wait (see WaitSignature).
type Agent struct {
	Key        Key
	State      State
	WaitingFor string
	WaitID     string
	// Evidence is the newest evidence of each source, ordered by source.
	Evidence []Evidence
	Since    int64
}
