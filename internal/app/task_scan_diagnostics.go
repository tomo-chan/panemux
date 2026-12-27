package app

import (
	domainagent "panemux/internal/domain/agent"
	"panemux/internal/ports"
)

// scanMetadataWithheldByAgent reads the scan-framing diagnostics each
// collection driver optionally exposes. The counts are scan inputs only;
// neither paths nor rollout contents leave the driver.
func scanMetadataWithheldByAgent(
	registrations []ports.AgentRegistration, raw rawSnapshot,
) map[domainagent.ID]int {
	out := map[domainagent.ID]int{}
	for _, r := range collectAdapters(registrations) {
		collected, ok := raw.Agents[r.id]
		if !ok {
			continue
		}
		diagnostic, ok := collected.(ports.ScanMetadataDiagnostics)
		if !ok {
			continue
		}
		if count, withheld := diagnostic.ScanMetadataWithheld(); withheld {
			out[r.id] = count
		}
	}
	return out
}

// logScanMetadataWithheld logs the onset and recovery of scan-metadata
// loss, not every collection while the state remains unchanged.
func (s *Service) logScanMetadataWithheld(host string, raw rawSnapshot) {
	counts := scanMetadataWithheldByAgent(s.registrations, raw)
	current := make(map[domainagent.ID]bool, len(counts))
	for id := range counts {
		current[id] = true
	}

	s.mu.Lock()
	previous := s.scanMetadataLogged[host]
	s.scanMetadataLogged[host] = current
	s.mu.Unlock()

	where := hostName(host)
	for _, r := range collectAdapters(s.registrations) {
		now := current[r.id]
		was := previous[r.id]
		switch {
		case now && !was:
			s.opts.Logf("task collection on %s: %s: scan metadata withheld for %d rollout scan inputs",
				where, r.id, counts[r.id])
		case !now && was:
			s.opts.Logf("task collection on %s: %s: scan metadata available again", where, r.id)
		}
	}
}
