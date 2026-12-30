package hostagent

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"panemux/internal/hostagent/hostagentpb"
)

func TestGRPCProtocolIntegration(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	service := newObservationTestService(func(_ context.Context, script string) ([]byte, error) {
		return syntheticCollection(script), nil
	}, nil)
	defer service.Close()
	server := NewServer(ServerOptions{Collect: observeLocal(service), Interval: time.Hour})
	done := make(chan error, 1)
	go func() { done <- server.Serve(context.Background(), listener) }()

	conn, err := grpc.NewClient("passthrough:///hostagent",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", listener.Addr().String())
		}))
	require.NoError(t, err)
	defer conn.Close()
	rpc := hostagentpb.NewHostAgentClient(conn)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	hello, err := rpc.Hello(ctx, &hostagentpb.HelloRequest{})
	require.NoError(t, err)
	require.EqualValues(t, Protocol, hello.GetProtocol())
	require.NotNil(t, hello.GetServerTime())

	subscription, err := rpc.Subscribe(ctx, &hostagentpb.SubscribeRequest{
		Host: "remote", SubscriptionId: "integration"})
	require.NoError(t, err)
	snapshot, err := subscription.Recv()
	require.NoError(t, err)
	require.Equal(t, "remote", snapshot.GetHost().GetName())
	require.EqualValues(t, 1, snapshot.GetSequence())
	require.Equal(t, "ok", snapshot.GetHost().GetStatus())
	pong, err := rpc.Ping(ctx, &hostagentpb.PingRequest{Id: 7, SubscriptionId: "integration"})
	require.NoError(t, err)
	require.EqualValues(t, 7, pong.GetId())
	require.EqualValues(t, 1, pong.GetSnapshotSequence())
	require.NotNil(t, pong.GetObservedAt())
	stopped, err := rpc.Stop(ctx, &hostagentpb.StopRequest{Id: 9})
	require.NoError(t, err)
	require.EqualValues(t, 9, stopped.GetId())
	select {
	case err = <-done:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("agent did not stop after the Stop RPC")
	}
}
