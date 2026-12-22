package hostagent

import (
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	domainagent "panemux/internal/domain/agent"
)

func TestProtocolPingAndIdleExit(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	svc := tasks.New(tasks.Options{RunLocal: func(context.Context, string) ([]byte, error) {
		return nil, context.DeadlineExceeded
	}})
	defer svc.Close()
	server := NewServer(ServerOptions{Collect: svc.ReadLocalObservation,
		IdleTimeout: 40 * time.Millisecond, Interval: time.Hour})
	done := make(chan error, 1)
	go func() { done <- server.Serve(context.Background(), listener) }()
	conn, err := net.Dial("tcp", listener.Addr().String())
	require.NoError(t, err)
	dec, enc := json.NewDecoder(conn), json.NewEncoder(conn)
	var msg Message
	require.NoError(t, dec.Decode(&msg))
	require.Equal(t, Protocol, msg.Protocol)
	require.NoError(t, enc.Encode(Request{Op: "subscribe", Host: "remote"}))
	require.NoError(t, dec.Decode(&msg))
	require.Equal(t, "snapshot", msg.Op)
	require.Equal(t, "remote", msg.Host.Name)
	require.Equal(t, domainagent.HostError, msg.Host.Status)
	require.NoError(t, enc.Encode(Request{Op: "ping", ID: 7}))
	require.NoError(t, dec.Decode(&msg))
	require.Equal(t, "pong", msg.Op)
	require.Equal(t, uint64(7), msg.ID)
	require.NoError(t, conn.Close())
	select {
	case err = <-done:
		require.NoError(t, err)
	case <-time.After(time.Second):
		t.Fatal("idle agent did not exit")
	}
}
