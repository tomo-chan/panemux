package api

import (
	"net/http"
	"sort"
	"strings"
	"time"

	"panemux/internal/ports"
	"panemux/internal/relay"
)

// SetDiagnosticsRelay connects the relay router's live backlog reader. The
// callback must return only host identities, counts, and ages.
func (h *Handler) SetDiagnosticsRelay(status func() relay.DeliveryStatus) {
	h.diagnosticsRelay = status
}

// DiagnosticsRecorder returns the recording port composition shares with
// transport and adapter seams.
func (h *Handler) DiagnosticsRecorder() ports.DiagnosticsRecorder {
	return h.diagnostics
}

// GetDiagnostics answers GET /api/diagnostics with the process-lifetime,
// memory-only counters. The response carries counts, durations, fixed action
// names, and configured host names only.
func (h *Handler) GetDiagnostics(w http.ResponseWriter, _ *http.Request) {
	snapshot := h.diagnostics.Snapshot()
	if h.diagnosticsRelay != nil {
		snapshot.Relay = relayDiagnostics(h.diagnosticsRelay())
	}
	writeJSON(w, snapshot)
}

func relayDiagnostics(status relay.DeliveryStatus) ports.DiagnosticRelay {
	names := make([]string, 0, len(status.ByDestination))
	for name := range status.ByDestination {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		return diagnosticsHostName(names[i]) < diagnosticsHostName(names[j])
	})
	result := ports.DiagnosticRelay{Destinations: make([]ports.DiagnosticRelayDestination, 0, len(names))}
	for _, name := range names {
		entry := status.ByDestination[name]
		result.Destinations = append(result.Destinations, ports.DiagnosticRelayDestination{
			Host:               diagnosticsHostName(name),
			Pending:            entry.Pending,
			OldestPendingAgeMS: diagnosticMilliseconds(entry.OldestPendingFor),
		})
	}
	return result
}

func diagnosticMilliseconds(elapsed time.Duration) uint64 {
	if elapsed <= 0 {
		return 0
	}
	return uint64(elapsed / time.Millisecond)
}

// diagnosticsHostName presents relay protocol identities as the configured
// host names used by every other diagnostics series.
func diagnosticsHostName(name string) string {
	host := strings.TrimPrefix(name, "ssh:")
	if name != "local" && host == "local" {
		return "ssh:local"
	}
	return host
}
