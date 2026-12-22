package app

import "context"

// Launch starts a new task through the launch use case.
func (s *Service) Launch(ctx context.Context, req LaunchRequest) (Launched, error) {
	return s.taskLauncher.Launch(ctx, req) //nolint:wrapcheck // transparent application delegation
}

// Resume reopens a stopped task through the launch use case.
func (s *Service) Resume(ctx context.Context, host, agentName, sessionID string) (Launched, error) {
	return s.taskLauncher.Resume(ctx, host, agentName, sessionID) //nolint:wrapcheck // transparent application delegation
}

// CanLaunch reports whether a new task of the agent can be started.
func (s *Service) CanLaunch(id string) bool { return s.taskLauncher.CanLaunch(id) }

// LaunchAgents are the agents that can be launched, in registration order.
func (s *Service) LaunchAgents() []string { return s.taskLauncher.LaunchAgents() }
