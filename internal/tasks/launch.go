package tasks

import (
	"context"

	"panemux/internal/agent"
	"panemux/internal/app"
)

// Launching and resuming tasks (issues #257 and #264) is owned by
// internal/app. This file is the task core's transitional compatibility
// facade: it keeps the request, response and error types the API and the
// unmoved task-core tests use while delegating the use case itself.

// ErrInvalidLaunch is a launch or resume refused before anything ran.
var ErrInvalidLaunch = app.ErrInvalidLaunch

// ErrNoStoppedTask is a resume whose session is not a stopped task of that
// agent on the host.
var ErrNoStoppedTask = app.ErrNoStoppedTask

// LaunchError is a launch the host itself refused. Code is one of the words
// the launch script prints; the message is fixed per code, so nothing the
// host prints reaches the operator's screen.
type LaunchError = app.LaunchError

// The words the launch script refuses with, one per way a host can refuse.
// An agent driver's fragment may add its own.
const (
	RefusedNoTmux = app.RefusedNoTmux
	RefusedNoCWD  = app.RefusedNoCWD
	// RefusedNoClaude, RefusedNoCodex and RefusedNoDevin are refusedNoAgent
	// of each: the script found no binary of the agent.
	RefusedNoClaude        = "no-claude"
	RefusedNoCodex         = "no-codex"
	RefusedNoDevin         = "no-devin"
	RefusedTmuxExists      = app.RefusedTmuxExists
	RefusedTmuxFailed      = app.RefusedTmuxFailed
	RefusedPromptFile      = app.RefusedPromptFile
	RefusedShellNoHandover = app.RefusedShellNoHandover
	RefusedUnsupported     = app.RefusedUnsupported
)

// LaunchRequest is a new task: the host ("" for the panemux host), the agent
// (AgentClaude when empty), the directory it starts in, and its first
// instruction.
type LaunchRequest struct {
	Host   string
	Agent  string
	CWD    string
	Prompt string
}

// Launched is a task that was started or resumed. A new codex or devin task
// has no TaskID or SessionID: the agent picks its session ID itself once it
// runs, so the task is known by TmuxSession until a collection finds it there.
type Launched struct {
	TaskID      string `json:"id,omitempty"`
	SessionID   string `json:"session_id,omitempty"`
	TmuxSession string `json:"tmux_session"`
}

// Launch starts a new task of an agent that declares launch on a host.
// The service is the transitional facade; internal/app owns the use case.
func (s *Service) Launch(ctx context.Context, req LaunchRequest) (Launched, error) {
	launched, err := s.taskLauncher.Launch(ctx, app.LaunchRequest{
		Host: req.Host, Agent: req.Agent, CWD: req.CWD, Prompt: req.Prompt,
	})
	if err != nil {
		return Launched{}, err
	}
	return launchedTask(launched), nil
}

// Resume reopens a stopped task of an agent that declares resume — `claude
// --resume`, `codex resume`, `devin --resume` — in the working directory its
// conversation record carries. The session must be listed as a stopped task
// of that agent on the host right now: the application service collects the
// host again first, so an ID the dashboard did not list is never passed to
// the agent.
func (s *Service) Resume(ctx context.Context, host, agentName, sessionID string) (Launched, error) {
	launched, err := s.taskLauncher.Resume(ctx, host, agentName, sessionID)
	if err != nil {
		return Launched{}, err
	}
	return launchedTask(launched), nil
}

func launchedTask(launched app.Launched) Launched {
	return Launched{TaskID: launched.TaskID, SessionID: launched.SessionID, TmuxSession: launched.TmuxSession}
}

// CanLaunch reports whether a new task of the agent can be started.
func (s *Service) CanLaunch(id string) bool { return s.taskLauncher.CanLaunch(id) }

// LaunchAgents are the agents that can be launched, in registration order.
func (s *Service) LaunchAgents() []string { return s.taskLauncher.LaunchAgents() }

// refusedNoAgent is the code the launch script refuses with when it finds
// no binary of the agent.
func refusedNoAgent(id agent.ID) string { return "no-" + string(id) }
