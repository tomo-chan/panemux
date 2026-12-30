package hostagent

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	domainagent "panemux/internal/domain/agent"
	"panemux/internal/hostagent/hostagentpb"
)

func TestGRPCPingAndIdleExit(t *testing.T) {
	server := NewServer(ServerOptions{
		Collect: func(context.Context, bool) domainagent.Observation {
			return staticObservation{result: domainagent.HostResult{Status: domainagent.HostOK}}
		},
		IdleTimeout: 40 * time.Millisecond,
		Interval:    time.Hour,
	})
	address, shutdown := serveGRPCTestServer(t, server)
	conn := grpcTestConn(t, address)
	rpc := hostagentpb.NewHostAgentClient(conn)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	subscription, err := rpc.Subscribe(ctx, &hostagentpb.SubscribeRequest{Host: "remote", SubscriptionId: "idle"})
	require.NoError(t, err)
	snapshot, err := subscription.Recv()
	require.NoError(t, err)
	require.Equal(t, "remote", snapshot.GetHost().GetName())
	require.EqualValues(t, 1, snapshot.GetSequence())
	pong, err := rpc.Ping(ctx, &hostagentpb.PingRequest{Id: 7, SubscriptionId: "idle"})
	require.NoError(t, err)
	require.EqualValues(t, 7, pong.GetId())
	require.EqualValues(t, 1, pong.GetSnapshotSequence())
	require.NoError(t, conn.Close())
	shutdown()
}
