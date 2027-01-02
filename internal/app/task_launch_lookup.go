package app

import (
	"context"
	"fmt"

	domainagent "panemux/internal/domain/agent"
	"panemux/internal/ports"
)

// FindResumeTarget is the launch use case's narrow read of task state. It
// collects the host fully, finds the stopped task the resume names, and
// reports whether its tmux session is occupied. The service implements it so
// the launcher depends only on the port, not on the concrete service it is
// composed with.
func (s *Service) FindResumeTarget(
	ctx context.Context, host, agentName, sessionID, tmuxSession string,
) (ports.ResumeTarget, bool, error) {
	result, list := s.measureFullCollection(host, func() (HostResult, []Task) {
		return s.collectHost(ctx, host)
	})
	if result.Status != HostOK {
		return ports.ResumeTarget{}, false, fmt.Errorf("collect %s before resuming: %s", hostName(host), resultError(result))
	}
	for _, task := range list {
		if task.Agent != agentName || task.SessionID != sessionID || task.State != domainagent.StateStop {
			continue
		}
		return ports.ResumeTarget{
			CWD:                 task.CWD,
			TmuxSessionOccupied: agentRunsInTmuxSession(list, tmuxSession),
		}, true, nil
	}
	return ports.ResumeTarget{}, false, nil
}

// InvalidateObservation implements the launch application's observation
// invalidation port. The public method is the composition seam between the
// service and launcher; revision ownership itself remains in the service.
func (s *Service) InvalidateObservation(name string) {
	s.invalidateObservation(name)
}

// ResetProbe implements the launch application's probe reset port. Clearing
// the answer changes what Availability computes, so the reset is reported
// through the same availability publication path as collections and the
// other probe-reset callers.
func (s *Service) ResetProbe(name string) {
	s.observer.ClearProbe(name)
	s.availabilityObserved(name)
}

// agentRunsInTmuxSession reports whether any running task — claude, codex,
// devin, or one whose state could not be read — was collected inside the
// named tmux session. A resume adds itself to a session of its name only
// when none is.
func agentRunsInTmuxSession(list []Task, name string) bool {
	for _, task := range list {
		if task.Location.Kind == LocationTmux && task.Location.TmuxSession == name {
			return true
		}
	}
	return false
}
