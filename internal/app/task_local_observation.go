package app

import (
	"context"
	"time"

	domainagent "panemux/internal/domain/agent"
	"panemux/internal/ports"
)

// LocalObservation retains one local collection for rendering to multiple SSH aliases.
// It is immutable: building another host view does not repeat shell execution.
type LocalObservation struct {
	at     time.Time
	result HostResult
	raw    rawSnapshot
	regs   []ports.AgentRegistration
	full   bool
	ok     bool
}

func (s *Service) ReadLocalObservation(ctx context.Context, full bool) LocalObservation {
	mode := ports.HostCollectionLive
	if full {
		mode = ports.HostCollectionFull
	}
	result, raw, at, ok := s.collectRaw(ctx, "", mode)
	at = at.Truncate(time.Second)
	if ok {
		result.CollectedAt = &at
	}
	return LocalObservation{at: at, raw: raw, result: result, regs: s.registrations, full: full, ok: ok}
}

func (o LocalObservation) Snapshot(name string) (HostResult, []Task) {
	result := o.result
	result.Name = name
	if !o.ok {
		return result, nil
	}
	if !o.full {
		return result, deriveLiveTasks(o.regs, name, o.raw, o.at)
	}
	list, unreadable, formats := deriveTasksWithDiagnostics(o.regs, name, o.raw, o.at)
	result.CollectAvailability = map[domainagent.ID]Availability{}
	for _, adapter := range collectAdapters(o.regs) {
		result.CollectAvailability[adapter.id] = collectAvailabilityOf(adapter.id, formats[adapter.id])
	}
	result.UnreadableStateFiles = unreadable
	return result, list
}

// CollectedAt reports freshness without rebuilding a host's task view.
func (o LocalObservation) CollectedAt() *time.Time { return o.result.CollectedAt }
