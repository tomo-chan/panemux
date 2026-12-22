package tasks

import (
	"context"

	"panemux/internal/app"
)

// Launching and resuming tasks (issues #257 and #264) is owned by
// internal/app. This file keeps the API compatibility names and response
// shape while delegating the use case itself.

var ErrInvalidLaunch = app.ErrInvalidLaunch
var ErrNoStoppedTask = app.ErrNoStoppedTask

type LaunchError = app.LaunchError
type LaunchRequest = app.LaunchRequest

// Launched is a task that was started or resumed. A new codex or devin task
// has no TaskID or SessionID: the agent picks its session ID itself once it
// runs, so the task is known by TmuxSession until a collection finds it there.
type Launched struct {
	TaskID      string `json:"id,omitempty"`
	SessionID   string `json:"session_id,omitempty"`
	TmuxSession string `json:"tmux_session"`
}

const (
	RefusedNoTmux          = app.RefusedNoTmux
	RefusedNoCWD           = app.RefusedNoCWD
	RefusedNoClaude        = "no-claude"
	RefusedNoCodex         = "no-codex"
	RefusedNoDevin         = "no-devin"
	RefusedTmuxExists      = app.RefusedTmuxExists
	RefusedTmuxFailed      = app.RefusedTmuxFailed
	RefusedPromptFile      = app.RefusedPromptFile
	RefusedShellNoHandover = app.RefusedShellNoHandover
	RefusedUnsupported     = app.RefusedUnsupported
)

// Launch starts a new task through the embedded application service and
// returns the API compatibility response shape.
func (s *Service) Launch(ctx context.Context, req LaunchRequest) (Launched, error) {
	launched, err := s.Service.Launch(ctx, app.LaunchRequest(req))
	if err != nil {
		return Launched{}, err //nolint:wrapcheck // transparent application delegation
	}
	return launchedTask(launched), nil
}

// Resume reopens a stopped task through the embedded application service and
// returns the API compatibility response shape.
func (s *Service) Resume(ctx context.Context, host, agentName, sessionID string) (Launched, error) {
	launched, err := s.Service.Resume(ctx, host, agentName, sessionID)
	if err != nil {
		return Launched{}, err //nolint:wrapcheck // transparent application delegation
	}
	return launchedTask(launched), nil
}

func launchedTask(launched app.Launched) Launched {
	return Launched{TaskID: launched.TaskID, SessionID: launched.SessionID, TmuxSession: launched.TmuxSession}
}
