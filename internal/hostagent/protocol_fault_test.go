package hostagent

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"
	domainagent "panemux/internal/domain/agent"
	"panemux/internal/hostagent/hostagentpb"
)

type oneConnListener struct {
	conn       net.Conn
	closed     chan struct{}
	acceptOnce sync.Once
	closeOnce  sync.Once
}

func (l *oneConnListener) Accept() (net.Conn, error) {
	accepted := false
	l.acceptOnce.Do(func() { accepted = true })
	if accepted {
		return l.conn, nil
	}
	<-l.closed
	return nil, net.ErrClosed
}
func (l *oneConnListener) Close() error {
	l.closeOnce.Do(func() { close(l.closed) })
	return nil
}
func (*oneConnListener) Addr() net.Addr { return &net.UnixAddr{Net: "unix"} }

func servePipeRPCs(t *testing.T, handlers hostAgentRPCHandlers) net.Conn {
	t.Helper()
	local, peer := net.Pipe()
	listener := &oneConnListener{conn: peer, closed: make(chan struct{})}
	server := grpc.NewServer()
	hostagentpb.RegisterHostAgentServer(server, handlers)
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		_ = listener.Close()
		_ = local.Close()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("single-connection gRPC server did not stop")
		}
	})
	return local
}

func TestStopProtocolFailuresAndReadinessCancellation(t *testing.T) {
	path := isolatedRuntime(t)
	staleSocket(t, path)
	for _, test := range []struct {
		setup func(*testing.T) net.Conn
		name  string
	}{
		{name: "transport closed", setup: func(*testing.T) net.Conn {
			local, peer := net.Pipe()
			_ = peer.Close()
			return local
		}},
		{name: "rpc failure", setup: func(t *testing.T) net.Conn {
			return servePipeRPCs(t, hostAgentRPCHandlers{stop: func(context.Context,
				*hostagentpb.StopRequest) (*hostagentpb.StopResponse, error) {
				return nil, errors.New("stop unavailable")
			}})
		}},
		{name: "wrong ack", setup: func(t *testing.T) net.Conn {
			return servePipeRPCs(t, hostAgentRPCHandlers{stop: func(_ context.Context,
				req *hostagentpb.StopRequest) (*hostagentpb.StopResponse, error) {
				return &hostagentpb.StopResponse{Id: req.GetId() + 1}, nil
			}})
		}},
		{name: "socket retained", setup: func(t *testing.T) net.Conn {
			return servePipeRPCs(t, hostAgentRPCHandlers{stop: func(_ context.Context,
				req *hostagentpb.StopRequest) (*hostagentpb.StopResponse, error) {
				return &hostagentpb.StopResponse{Id: req.GetId()}, nil
			}})
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
			defer cancel()
			require.Error(t, stopConnection(ctx, test.setup(t), path))
		})
	}
	file, err := privateFile(path + ".log")
	require.NoError(t, err)
	defer file.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = waitForStart(ctx, path, file, make(chan error))
	require.ErrorIs(t, err, context.Canceled)
}

func TestAgentMalformedMessagesAndTransportErrors(t *testing.T) {
	invalidTime := &timestamppb.Timestamp{Seconds: -62135596801}
	for _, test := range []struct {
		err  error
		pong *hostagentpb.Pong
		name string
	}{
		{name: "rpc failure", err: io.ErrClosedPipe},
		{name: "mismatched pong", pong: &hostagentpb.Pong{Id: 99, ObservedAt: timestamppb.Now()}},
		{name: "invalid pong time", pong: &hostagentpb.Pong{Id: 1, ObservedAt: invalidTime}},
	} {
		t.Run(test.name, func(t *testing.T) {
			rpc := hostAgentClientHandlers{ping: func(_ context.Context, _ *hostagentpb.PingRequest,
				_ ...grpc.CallOption) (*hostagentpb.Pong, error) {
				if test.err != nil {
					return nil, test.err
				}
				return test.pong, nil
			}}
			s := unitStream(unitHostConnection(t, rpc))
			require.Error(t, s.ping(context.Background()))
		})
	}

	address := serveHostAgentRPCs(t, hostAgentRPCHandlers{
		hello: func(context.Context, *hostagentpb.HelloRequest) (*hostagentpb.HelloResponse, error) {
			return &hostagentpb.HelloResponse{Protocol: Protocol, ServerTime: timestamppb.Now()}, nil
		},
		subscribe: func(*hostagentpb.SubscribeRequest, hostagentpb.HostAgent_SubscribeServer) error {
			return errors.New("subscription failed")
		},
		ping: func(_ context.Context, req *hostagentpb.PingRequest) (*hostagentpb.Pong, error) {
			return &hostagentpb.Pong{Id: req.GetId(), ObservedAt: timestamppb.Now()}, nil
		},
	})
	conn := directHostConnection(t, address)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	stream, err := newStream(ctx, conn, "remote", false)
	require.NoError(t, err, "gRPC reports a handler failure on the stream after it opens")
	defer stream.close()
	_, err = stream.observe(ctx)
	require.ErrorContains(t, err, "read agent")

	message := Message{}
	adjustObservationClock(&message, time.Hour)
	require.Nil(t, message.Host.CollectedAt)
}

func TestServerRejectsInvalidRequestsAndJoinsFailedConnections(t *testing.T) {
	server := NewServer(ServerOptions{Collect: func(context.Context, bool) domainagent.Observation {
		return staticObservation{result: domainagent.HostResult{Status: domainagent.HostOK}}
	}})
	address, _ := serveGRPCTestServer(t, server)
	rpc := hostagentpb.NewHostAgentClient(grpcTestConn(t, address))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	tooLongID, err := rpc.Subscribe(ctx, &hostagentpb.SubscribeRequest{
		Host: "remote", SubscriptionId: strings.Repeat("s", 129)})
	require.NoError(t, err)
	_, err = tooLongID.Recv()
	require.Error(t, err)
	_, err = rpc.Ping(ctx, &hostagentpb.PingRequest{Id: 1})
	require.Error(t, err)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	require.NoError(t, listener.Close())
	require.Error(t, server.Serve(context.Background(), listener))
}

func TestWaitForStartPreservesChildExitDiagnostics(t *testing.T) {
	file, err := os.CreateTemp(t.TempDir(), "log-*")
	require.NoError(t, err)
	require.NoError(t, file.Close())
	_, err = waitForStart(context.Background(), "relative", file, closedExit())
	require.Error(t, err)
}

func closedExit() <-chan error {
	ch := make(chan error, 1)
	ch <- errors.New("child failed")
	return ch
}

func TestStopConnectionAddsDeadlineWhenCallerHasNone(t *testing.T) {
	address := serveHostAgentRPCs(t, hostAgentRPCHandlers{stop: func(
		_ context.Context, req *hostagentpb.StopRequest,
	) (*hostagentpb.StopResponse, error) {
		return &hostagentpb.StopResponse{Id: req.GetId()}, nil
	}})
	conn, err := net.Dial("tcp", address)
	require.NoError(t, err)
	require.NoError(t, stopConnection(context.Background(), conn, "agent.sock"))
}
