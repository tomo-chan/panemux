package hosttools

import (
	"context"
	"io"
	"testing"

	"github.com/stretchr/testify/require"
	"panemux/internal/host"
)

type basicAgentTool struct{}

func (basicAgentTool) Check(context.Context, host.Host) State            { return State{Status: Installed} }
func (basicAgentTool) Install(context.Context, host.Host) (State, error) { return State{}, nil }

type enableFailure struct{ managedAgent }

func (enableFailure) Enable(context.Context, host.Host) (State, error) {
	return State{}, io.ErrClosedPipe
}

func TestAgentLifecycleRejectsUnsupportedPausedAndFailedOperations(t *testing.T) {
	for _, tool := range []Tool{basicAgentTool{}, &enableFailure{managedAgent{err: io.ErrClosedPipe}}} {
		service := New(Options{Tools: map[ID]Tool{AgentTool: tool}})
		_, err := service.EnableAgent(context.Background(), "missing")
		require.ErrorIs(t, err, ErrUnknownHost)
		_, err = service.EnableAgent(context.Background(), host.Local)
		require.Error(t, err)
		require.Error(t, service.StopAgent(context.Background(), host.Local))
		resume, err := service.calls.Pause(context.Background(), AgentTool, host.Local)
		require.NoError(t, err)
		_, err = service.EnableAgent(context.Background(), host.Local)
		require.Error(t, err)
		require.Error(t, service.StopAgent(context.Background(), host.Local))
		resume()
		service.Close()
	}
	service := New(Options{Tools: map[ID]Tool{AgentTool: &managedAgent{err: io.ErrClosedPipe}}})
	defer service.Close()
	require.ErrorIs(t, service.StopAgent(context.Background(), host.Local), io.ErrClosedPipe)
}
