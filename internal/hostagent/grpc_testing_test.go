package hostagent

import (
	"context"
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	domainagent "panemux/internal/domain/agent"
	"panemux/internal/host"
	"panemux/internal/hostagent/hostagentpb"
)

type staticObservation struct {
	collectedAt *time.Time
	result      domainagent.HostResult
	tasks       []domainagent.Task
}

func (o staticObservation) Snapshot(name string) (domainagent.HostResult, []domainagent.Task) {
	result := o.result
	result.Name = name
	return result, o.tasks
}

func (o staticObservation) CollectedAt() *time.Time { return o.collectedAt }

func serveGRPCTestServer(t *testing.T, server *Server) (string, func()) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx, listener) }()
	var once sync.Once
	shutdown := func() {
		once.Do(func() {
			cancel()
			select {
			case err = <-done:
				require.NoError(t, err)
			case <-time.After(2 * time.Second):
				t.Fatal("test agent server did not stop")
			}
		})
	}
	t.Cleanup(shutdown)
	return listener.Addr().String(), shutdown
}

func grpcTestConn(t *testing.T, address string) *grpc.ClientConn {
	t.Helper()
	conn, err := grpc.NewClient("passthrough:///hostagent-test",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", address)
		}))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	return conn
}

func directHostConnection(t *testing.T, address string) *hostConnection {
	t.Helper()
	grpcConn := grpcTestConn(t, address)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	require.NoError(t, waitForConnection(ctx, grpcConn))
	rpc := hostagentpb.NewHostAgentClient(grpcConn)
	hello, err := rpc.Hello(ctx, &hostagentpb.HelloRequest{})
	require.NoError(t, err)
	serverTime, err := wireTime(hello.GetServerTime())
	require.NoError(t, err)
	connCtx, stop := context.WithCancel(context.Background())
	result := &hostConnection{rpc: rpc, grpcConn: grpcConn, cancel: stop, ctx: connCtx}
	if serverTime != nil {
		result.clockOffset = time.Since(*serverTime)
	}
	t.Cleanup(result.forceClose)
	return result
}

func newTestStream(t *testing.T, conn *hostConnection, name string, full bool) *stream {
	t.Helper()
	require.True(t, conn.acquire())
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	stream, err := newStream(ctx, conn, name, full)
	if err != nil {
		conn.release()
	}
	require.NoError(t, err)
	t.Cleanup(stream.close)
	return stream
}

type hostAgentRPCHandlers struct {
	hostagentpb.UnimplementedHostAgentServer
	hello     func(context.Context, *hostagentpb.HelloRequest) (*hostagentpb.HelloResponse, error)
	subscribe func(*hostagentpb.SubscribeRequest, hostagentpb.HostAgent_SubscribeServer) error
	ping      func(context.Context, *hostagentpb.PingRequest) (*hostagentpb.Pong, error)
	stop      func(context.Context, *hostagentpb.StopRequest) (*hostagentpb.StopResponse, error)
}

func (h hostAgentRPCHandlers) Hello(
	ctx context.Context, req *hostagentpb.HelloRequest,
) (*hostagentpb.HelloResponse, error) {
	if h.hello != nil {
		return h.hello(ctx, req)
	}
	return h.UnimplementedHostAgentServer.Hello(ctx, req)
}

func (h hostAgentRPCHandlers) Subscribe(
	req *hostagentpb.SubscribeRequest, stream hostagentpb.HostAgent_SubscribeServer,
) error {
	if h.subscribe != nil {
		return h.subscribe(req, stream)
	}
	return h.UnimplementedHostAgentServer.Subscribe(req, stream)
}

func (h hostAgentRPCHandlers) Ping(ctx context.Context, req *hostagentpb.PingRequest) (*hostagentpb.Pong, error) {
	if h.ping != nil {
		return h.ping(ctx, req)
	}
	return h.UnimplementedHostAgentServer.Ping(ctx, req)
}

func (h hostAgentRPCHandlers) Stop(
	ctx context.Context, req *hostagentpb.StopRequest,
) (*hostagentpb.StopResponse, error) {
	if h.stop != nil {
		return h.stop(ctx, req)
	}
	return h.UnimplementedHostAgentServer.Stop(ctx, req)
}

func serveHostAgentRPCs(t *testing.T, handlers hostAgentRPCHandlers) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := grpc.NewServer()
	hostagentpb.RegisterHostAgentServer(server, handlers)
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("test gRPC server did not stop")
		}
	})
	return listener.Addr().String()
}

func grpcAgentInput(socket string) inputFunc {
	return func(_ context.Context, _ host.Host, script string, _ io.Reader, _ ...string) ([]byte, error) {
		switch script {
		case checkScript:
			return fmt.Appendf(nil, "::panemux-agent\n{\"version\":\"dev\",\"protocol\":%d}\n", Protocol), nil
		case startScript:
			return fmt.Appendf(nil, "::panemux-agent\n{\"socket\":%q}\n", socket), nil
		default:
			return nil, fmt.Errorf("unexpected agent script")
		}
	}
}

func fixedStartTool() *Tool {
	return NewTool(grpcAgentInput("/runtime/demo/agent.sock"), Source{})
}
