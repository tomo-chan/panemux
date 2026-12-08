package tasks

import (
	"context"
	"panemux/internal/agent"
	"time"
)

// LocalObservation retains one local collection for rendering to multiple SSH aliases.
// It is immutable: building another host view does not repeat shell execution.
type LocalObservation struct {
	at     time.Time
	result HostResult
	raw    rawSnapshot
	full   bool
	ok     bool
}

func (s *Service) ReadLocalObservation(ctx context.Context, full bool) LocalObservation {
	run := collectPlan.live
	if full {
		run = collectPlan.full
	}
	result, raw, at, ok := s.collectRaw(ctx, "", run)
	at = at.Truncate(time.Second)
	if ok {
		result.CollectedAt = &at
	}
	return LocalObservation{raw: raw, result: result, at: at, full: full, ok: ok}
}

func (o LocalObservation) Snapshot(name string) (HostResult, []Task) {
	result := o.result
	result.Name = name
	if !o.ok {
		return result, nil
	}
	if !o.full {
		return result, buildLiveTasks(name, o.raw, o.at)
	}
	list, unreadable, formats := buildTasksWithDiagnostics(name, o.raw, o.at)
	result.CollectAvailability = map[agent.ID]Availability{}
	for _, adapter := range collectPlan.full.adapters {
		result.CollectAvailability[adapter.id] = collectAvailabilityOf(adapter.id, formats[adapter.id])
	}
	result.UnreadableStateFiles = unreadable
	return result, list
}

// CollectedAt reports freshness without rebuilding a host's task view.
func (o LocalObservation) CollectedAt() *time.Time { return o.result.CollectedAt }
