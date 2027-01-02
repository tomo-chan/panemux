package ports

import "time"

// DiagnosticTrafficKind names one measured transport kind. The values are
// fixed wire words; they intentionally carry no request, path, message, or
// terminal content.
type DiagnosticTrafficKind string

// DiagnosticBlockedUnmeasured marks a traffic operation whose transport seam
// cannot separate write/send blockage from waiting, receiving, or execution.
const DiagnosticBlockedUnmeasured time.Duration = -1

const (
	DiagnosticTerminalInput  DiagnosticTrafficKind = "terminal_input"
	DiagnosticTerminalOutput DiagnosticTrafficKind = "terminal_output"
	DiagnosticObservation    DiagnosticTrafficKind = "observation"
	DiagnosticMessage        DiagnosticTrafficKind = "message"
	DiagnosticPreview        DiagnosticTrafficKind = "preview"
)

// DiagnosticTaskAction names a task action whose state-check conflict is counted.
type DiagnosticTaskAction string

const (
	DiagnosticActionLaunch DiagnosticTaskAction = "launch"
	DiagnosticActionResume DiagnosticTaskAction = "resume"
	DiagnosticActionAttach DiagnosticTaskAction = "attach"
)

// DiagnosticLatencySeries is the in-memory summary of one latency series.
type DiagnosticLatencySeries struct {
	Count  uint64 `json:"count"`
	SumMS  uint64 `json:"sum_ms"`
	MaxMS  uint64 `json:"max_ms"`
	LastMS uint64 `json:"last_ms"`
}

// DiagnosticTraffic is the byte and operation count of one kind on one host,
// with the time its synchronous transport operations were blocked.
type DiagnosticTraffic struct {
	Bytes          uint64                  `json:"bytes"`
	Writes         uint64                  `json:"writes"`
	Blocked        DiagnosticLatencySeries `json:"blocked"`
	StalledMSTotal uint64                  `json:"stalled_ms_total"`
}

// DiagnosticHost is the diagnostics collected for one configured host.
type DiagnosticHost struct {
	Traffic     map[DiagnosticTrafficKind]DiagnosticTraffic `json:"traffic"`
	Name        string                                      `json:"name"`
	Collection  DiagnosticLatencySeries                     `json:"collection"`
	Propagation DiagnosticLatencySeries                     `json:"propagation"`
}

// DiagnosticTaskConflicts counts state-check refusals by action. CLIMissing
// additionally counts the launch/resume refusals caused by a missing agent CLI.
type DiagnosticTaskConflicts struct {
	Launch     uint64 `json:"launch"`
	Resume     uint64 `json:"resume"`
	Attach     uint64 `json:"attach"`
	CLIMissing uint64 `json:"cli_missing"`
}

// DiagnosticRelayDestination is the router backlog of one destination host.
type DiagnosticRelayDestination struct {
	Host               string `json:"host"`
	Pending            int    `json:"pending"`
	OldestPendingAgeMS uint64 `json:"oldest_pending_age_ms"`
}

// DiagnosticRelay is the relay diagnostics surface.
type DiagnosticRelay struct {
	Destinations []DiagnosticRelayDestination `json:"destinations"`
}

// DiagnosticsSnapshot is the process-lifetime diagnostics response. It is
// data only: fixed kind/action names, configured host names, counts, byte
// totals, and durations.
type DiagnosticsSnapshot struct {
	StartedAt     time.Time               `json:"started_at"`
	Hosts         []DiagnosticHost        `json:"hosts"`
	Relay         DiagnosticRelay         `json:"relay"`
	TaskConflicts DiagnosticTaskConflicts `json:"task_conflicts"`
}

// DiagnosticsRecorder is the port through which application seams record
// diagnostics. Implementations must retain no content-bearing value; host is
// a configured host name or empty for the panemux host.
type DiagnosticsRecorder interface {
	// RecordTraffic records bytes for one operation. A negative blocked duration,
	// normally DiagnosticBlockedUnmeasured, omits a blocked-latency sample.
	RecordTraffic(host string, kind DiagnosticTrafficKind, bytes int, blocked time.Duration)
	RecordCollection(host string, elapsed time.Duration)
	RecordPropagation(host string, elapsed time.Duration)
	RecordTaskConflict(action DiagnosticTaskAction, cliMissing bool)
}

// DiagnosticsReader reads a point-in-time diagnostics copy.
type DiagnosticsReader interface {
	Snapshot() DiagnosticsSnapshot
}

// Diagnostics is the composed recorder/reader port.
type Diagnostics interface {
	DiagnosticsRecorder
	DiagnosticsReader
}
