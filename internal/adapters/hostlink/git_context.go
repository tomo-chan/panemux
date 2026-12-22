package hostlink

import (
	"context"
	"fmt"

	"panemux/internal/hostexec"
	"panemux/internal/session"
)

// GitInspector resolves Git metadata over a host's already-open collection
// connection. It never dials: a host with no connection open reports an
// error, and the next collection sets one up.
type GitInspector struct {
	execution *hostexec.Pool
}

// NewGitInspector adapts the shared execution pool's current connections to
// task Git-metadata inspection.
func NewGitInspector(execution *hostexec.Pool) *GitInspector {
	return &GitInspector{execution: execution}
}

// InspectGitContext resolves Git metadata for cwd on a remote host.
func (i *GitInspector) InspectGitContext(ctx context.Context, hostName, cwd string) (session.GitContext, error) {
	conn := i.execution.Current(hostName)
	if conn == nil {
		return session.GitContext{}, fmt.Errorf("no connection to %s", hostName)
	}
	gitCtx, err := conn.InspectGitContext(ctx, cwd)
	if err != nil {
		return session.GitContext{}, fmt.Errorf("inspect git context on %s: %w", hostName, err)
	}
	return gitCtx, nil
}
