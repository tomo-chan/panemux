package tasks

import (
	"context"
	"fmt"

	"panemux/internal/ports"
)

// FindResumeTarget is the launch application's transitional read of task
// state. It collects the host fully, finds the stopped task the resume
// names, and reports whether its tmux session is occupied. The general task
// state derivation still lives here until the next stage-5 change moves it.
func (s *Service) FindResumeTarget(
	ctx context.Context, host, agentName, sessionID, tmuxSession string,
) (ports.ResumeTarget, bool, error) {
	result, list := s.collectHost(ctx, host)
	if result.Status != HostOK {
		return ports.ResumeTarget{}, false, fmt.Errorf("collect %s before resuming: %s", hostName(host), resultError(result))
	}
	for _, task := range list {
		if task.Agent != agentName || task.SessionID != sessionID || task.State != StateStop {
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
// invalidation port. The public method is the transitional composition seam;
// revision ownership itself remains here until observation state moves.
func (s *Service) InvalidateObservation(name string) {
	s.invalidateObservation(name)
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
