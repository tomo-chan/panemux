package agent

import "regexp"

// ID is an agent's stable identifier: what records, task IDs and the API
// carry. It never changes once stored data names it.
type ID string

var validID = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

// ValidAgentID reports whether id has the shape of an agent ID. It does not
// say whether the ID is registered: stored data may name an agent this build
// does not know.
func ValidAgentID(id string) bool { return validID.MatchString(id) }

// Valid reports whether id has the shape of an ID. It does not say whether
// the ID is registered: a stored record may name an agent this build does not
// know.
func (id ID) Valid() bool { return ValidAgentID(string(id)) }

// Capability is one thing panemux can do with an agent. Capabilities are
// independent: an agent declares any subset.
type Capability string

// The capabilities an agent can declare.
const (
	// Detect: its processes are recognized.
	Detect Capability = "detect"
	// Collect: its sessions are listed on the task board, with their state.
	Collect Capability = "collect"
	// Launch: panemux can start a new session of it.
	Launch Capability = "launch"
	// Resume: panemux can reopen one of its sessions.
	Resume Capability = "resume"
	// Workdir: its working directory and conversation log can be resolved.
	Workdir Capability = "workdir"
	// Summary: its sessions can be summarized.
	Summary Capability = "summary"
	// Usage: its usage limits and spend can be read (#345; no agent yet).
	Usage Capability = "usage"
	// Board: interactive processes appear as Board evidence in host observation.
	Board Capability = "board"
)

// SessionKey identifies one agent session: a session ID is unique only
// within its agent on its host. A pane, a PID and a tmux session are where a
// session is found, not what it is, so none of them is part of the key.
type SessionKey struct {
	// Host is the ssh_connections key, or "" for the panemux host.
	Host      string
	Agent     ID
	SessionID string
}

// Valid reports whether k identifies a session: its agent has the shape of an
// ID and its session ID is known. A session whose ID is not yet known has no
// key.
func (k SessionKey) Valid() bool { return k.Agent.Valid() && k.SessionID != "" }
