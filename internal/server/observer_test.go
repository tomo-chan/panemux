package server

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"panemux/internal/tasks"
)

func TestEnabledBoardStartsObservationWithoutABrowserSubscriber(t *testing.T) {
	e := newAPIEnv(t)
	e.cfg.AgentBoard.Enabled = true
	observed := make(chan struct{}, 1)
	e.srv.api.SetTaskService(composedTaskService(tasks.Options{}, nil, func(context.Context, string) ([]byte, error) {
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
	// Keep the port occupied: Start exercises observation startup without
	// leaving a listening server for the test to discover and shut down.
	require.Error(t, e.srv.Start())
	select {
	case <-observed:
	case <-time.After(time.Second):
		t.Fatal("enabled Board did not start its shared observer")
	}
}
