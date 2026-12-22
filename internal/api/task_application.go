package api

import (
	"context"

	"panemux/internal/app"
	"panemux/internal/session"
)

// GitContextInspector resolves Git metadata over a host's already-open task
// collection connection. Composition supplies the hostlink implementation.
type GitContextInspector interface {
	InspectGitContext(ctx context.Context, hostName, cwd string) (session.GitContext, error)
}

// TaskApplication is the API entry's task application service plus the
// transport-specific Git-context inspection the task metadata endpoint uses.
// The use cases themselves are the embedded application service.
type TaskApplication struct {
	*app.Service
	gitInspector GitContextInspector
}

// NewTaskApplication composes the API entry's task application boundary.
func NewTaskApplication(service *app.Service, gitInspector GitContextInspector) *TaskApplication {
	return &TaskApplication{Service: service, gitInspector: gitInspector}
}

// InspectGitContext resolves Git metadata for cwd on a remote host over the
// host's collection connection.
func (a *TaskApplication) InspectGitContext(ctx context.Context, hostName, cwd string) (session.GitContext, error) {
	return a.gitInspector.InspectGitContext(ctx, hostName, cwd) //nolint:wrapcheck // transparent adapter delegation
}
