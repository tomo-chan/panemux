package hosttools

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"panemux/internal/host"
)

type managedAgent struct {
	err            error
	stops, removes int
}

func (*managedAgent) Check(context.Context, host.Host) State { return State{Status: Installed} }
func (*managedAgent) Install(context.Context, host.Host) (State, error) {
	return State{Status: Installed}, nil
}
func (a *managedAgent) Stop(context.Context, host.Host) error   { a.stops++; return a.err }
func (a *managedAgent) Remove(context.Context, host.Host) error { a.removes++; return a.err }

func TestAgentLifecycleDrainsOnlyAgentCallsAndPreservesFailure(t *testing.T) {
	agent := &managedAgent{}
	service := New(Options{Tools: map[ID]Tool{AgentTool: agent, AgmsgTool: agent}})
	defer service.Close()
	other, err := service.BeginCall(AgmsgTool, host.Local)
	require.NoError(t, err)
	defer other()
	lease, err := service.BeginCall(AgentTool, host.Local)
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() { done <- service.StopAgent(context.Background(), host.Local) }()
	require.Eventually(t, func() bool { return service.Updating(AgentTool, host.Local) }, time.Second, time.Millisecond)
	select {
	case <-done:
		t.Fatal("stop must drain agent calls")
	default:
	}
	lease()
	require.NoError(t, <-done)
	require.Equal(t, 1, agent.stops)
	agent.err = errors.New("stop failed")
	require.ErrorIs(t, service.RemoveAgent(context.Background(), host.Local), agent.err)
	require.Equal(t, 1, agent.removes)
	require.EqualValues(t, 2, service.Revision(AgentTool, host.Local))
	require.Zero(t, service.Revision(AgmsgTool, host.Local))
	require.False(t, service.Updating(AgentTool, host.Local))
	require.ErrorIs(t, service.StopAgent(context.Background(), "missing"), ErrUnknownHost)
}
