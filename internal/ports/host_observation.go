package ports

import "context"

// HostCollectionMode selects the fixed observation script a host runs.
type HostCollectionMode int

const (
	// HostCollectionLive reads the running sessions only.
	HostCollectionLive HostCollectionMode = iota
	// HostCollectionFull also reads the stopped sessions' logs.
	HostCollectionFull
)

// TmuxPane is one pane process the host reported.
type TmuxPane struct {
	Session  string
	PanePID  int
	Selected bool
}

// HostCollection is one host's collection output after the line protocol has
// been read, before the application core assembles tasks from it. Agents is
// keyed by registry ID; each value is the collection driver part fed with
// that agent's rows and files.
type HostCollection struct {
	ProcessCWDs map[int]string
	PaneIDs     map[int]string
	Agents      map[string]AgentCollection
	Processes   []Process
	TmuxPanes   []TmuxPane
	Now         int64
}

// CLIProbeResult is the newest CLI probe answer for a configured host.
// Current is false when nothing has been probed there yet. Error carries
// the probe failure text exactly as it is shown after the core applies its
// display bounds.
type CLIProbeResult struct {
	Found   map[string]bool
	Error   string
	Current bool
}

// HostObserver is the host observation port. The implementation owns the
// fixed collection and probe scripts, their execution on local and SSH
// hosts, the line-protocol reader, and the asynchronous probe cache. The
// application core consumes only these plain values.
type HostObserver interface {
	// Collect runs one live or full collection on host ("" for the panemux
	// host). An error means the host's output cannot be trusted as a whole.
	Collect(context.Context, string, HostCollectionMode) (HostCollection, error)
	// StartProbe begins the host's CLI probe unless a fresh host answer or
	// an in-flight probe of its current generation exists. Reprobe begins one
	// regardless of age. ClearProbe drops the host's answer and advances its
	// generation, invalidating probes already running.
	StartProbe(string)
	Reprobe(string)
	ClearProbe(string)
	// CLIProbe returns the host's newest probe answer.
	CLIProbe(string) CLIProbeResult
	// RetainHosts resets probe state for SSH hosts that fall out of names and
	// returns the hosts whose probe state this call reset.
	RetainHosts([]string) []string
	// CancelProbes stops probe work and returns without waiting for probes
	// already started.
	CancelProbes()
	// WaitForProbes waits for probes already started. Neither lifecycle method
	// closes the shared host execution pool.
	WaitForProbes()
}
