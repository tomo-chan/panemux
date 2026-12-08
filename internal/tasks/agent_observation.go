package tasks

import (
	"context"
	"panemux/internal/host"
)

func (s *Service) agentObservation(ctx context.Context, name string, full bool) (HostResult, []Task, bool) {
	if s.opts.Observe == nil {
		return HostResult{}, nil, false
	}
	if err := s.checkHost(name); err != nil {
		return HostResult{}, nil, false
	}
	result, list, err := s.opts.Observe(ctx, name, full)
	if err != nil || result.Status != HostOK {
		return HostResult{}, nil, false
	}
	// A dismissed permission needs the normal derivation without its permission
	// record; keep that behavior in the existing collector until this wait ends.
	s.mu.Lock()
	dismissed := false
	for _, task := range list {
		if task.WaitSignature != "" && s.dismissedWaits[task.WaitSignature] {
			dismissed = true
			break
		}
	}
	s.mu.Unlock()
	if dismissed {
		return HostResult{}, nil, false
	}
	if full {
		s.recordCollectedAvailability(name, result.CollectAvailability)
		s.logUnreadableStateFiles(name, result.UnreadableStateFiles)
		s.rememberSummaryTasks(name, list)
		s.startProbe(name)
	}
	if s.opts.AfterCollection != nil {
		s.opts.AfterCollection(host.Host(name))
	}
	return result, list, true
}
