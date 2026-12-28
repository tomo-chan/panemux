package server

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestEnabledBoardDoesNotStartTaskObservationWithoutAConsumer(t *testing.T) {
	e := newAPIEnv(t)
	e.cfg.AgentBoard.Enabled = true
	observed := make(chan struct{}, 1)
	e.srv.api.SetTaskService(composedTaskService(
		serverTaskTestOptions{}, nil, func(context.Context, string) ([]byte, error) {
			select {
			case observed <- struct{}{}:
			default:
			}
			return []byte(fixtureLocalTaskCollection), nil
		}, nil))
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	e.srv.httpSrv.Addr = listener.Addr().String()
	// Keep the port occupied: Start exercises startup without leaving a
	// listening server for the test to discover and shut down. Agent Board's
	// relay is independent of task observation, so enablement alone must not
	// start polling hosts before any browser or REST consumer asks for tasks.
	require.Error(t, e.srv.Start())
	select {
	case <-observed:
		t.Fatal("enabled Board started task observation without a task consumer")
	case <-time.After(150 * time.Millisecond):
	}
}
