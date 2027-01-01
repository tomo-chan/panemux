package hostagent

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"
	domainagent "panemux/internal/domain/agent"
	"panemux/internal/host"
	"panemux/internal/hostagent/hostagentpb"
)

func TestClientReportsUnavailableChannelsAndCollectionErrors(t *testing.T) {
	for _, mode := range []string{"no-dialer", "dial-error", "protocol", "broken-stream", "collection-error"} {
		t.Run(mode, func(t *testing.T) {
			tool := fixedStartTool()
			var dial func(context.Context, host.Host, string) (net.Conn, error)
			if mode == "dial-error" {
				dial = func(context.Context, host.Host, string) (net.Conn, error) { return nil, io.ErrClosedPipe }
			}
			if mode == "protocol" {
				address := serveHostAgentRPCs(t, hostAgentRPCHandlers{
					hello: func(context.Context, *hostagentpb.HelloRequest) (*hostagentpb.HelloResponse, error) {
						return &hostagentpb.HelloResponse{Protocol: Protocol + 1, ServerTime: timestamppb.Now()}, nil
					},
				})
				dial = dialTCPTestServer(address)
			}
			client := NewClient(tool, dial)
			defer client.Close()
			if mode == "broken-stream" || mode == "collection-error" {
				lane, err := client.lane(clientKey{host: "remote"})
				require.NoError(t, err)
				rpc := hostAgentClientHandlers{ping: func(_ context.Context, _ *hostagentpb.PingRequest,
					_ ...grpc.CallOption) (*hostagentpb.Pong, error) {
					if mode == "broken-stream" {
						return nil, io.ErrClosedPipe
					}
					return &hostagentpb.Pong{Id: 1, ObservedAt: timestamppb.Now()}, nil
				}}
				state := unitStream(unitHostConnection(t, rpc))
				if mode == "collection-error" {
					state.latest = &Message{Host: domainagent.HostResult{Status: domainagent.HostError, Error: "collection failed"}}
				}
				lane.stream = state
			}
			ctx := context.Background()
			if mode == "no-dialer" || mode == "dial-error" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 50*time.Millisecond)
				defer cancel()
			}
			_, _, err := client.Observe(ctx, "remote", false)
			require.Error(t, err)
		})
	}
}

func TestSubscribeAndPingRespectApplicationCancellation(t *testing.T) {
	blocked := make(chan struct{})
	rpc := hostAgentClientHandlers{
		subscribe: func(_ context.Context, _ *hostagentpb.SubscribeRequest,
			_ ...grpc.CallOption) (hostagentpb.HostAgent_SubscribeClient, error) {
			return testSubscribeClient{headerBlock: blocked}, nil
		},
		ping: func(ctx context.Context, _ *hostagentpb.PingRequest, _ ...grpc.CallOption) (*hostagentpb.Pong, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}
	conn := unitHostConnection(t, rpc)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	_, err := newStream(ctx, conn, "", false)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	for _, alreadyCanceled := range []bool{true, false} {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
		if alreadyCanceled {
			cancel()
		}
		s := unitStream(conn)
		require.Error(t, s.ping(ctx))
		cancel()
	}
}

func TestLocalAgentUsesValidatedSocket(t *testing.T) {
	path := isolatedRuntime(t)
	listener, err := listen(path)
	require.NoError(t, err)
	service := newObservationTestService(func(_ context.Context, script string) ([]byte, error) {
		return syntheticCollection(script), nil
	}, nil)
	defer service.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- NewServer(ServerOptions{Collect: observeLocal(service)}).Serve(ctx, listener) }()
	defer func() { cancel(); require.NoError(t, <-done) }()
	tool := NewTool(grpcAgentInput(path), Source{})
	client := NewClient(tool, nil)
	defer client.Close()
	result, _, err := client.Observe(context.Background(), "", false)
	require.NoError(t, err)
	require.Equal(t, domainagent.HostOK, result.Status)
}

func TestIdleExpiryClosesOnlyIdleAdmittedStreams(t *testing.T) {
	require.Equal(t, 5*time.Second, idleSweepEvery, "the production sweep interval")
	saved := idleSweepEvery
	idleSweepEvery = 50 * time.Millisecond
	t.Cleanup(func() { idleSweepEvery = saved })
	client := NewClient(fixedStartTool(), nil)
	defer client.Close()
	lane, err := client.lane(clientKey{host: "idle"})
	require.NoError(t, err)
	conn, closed := closingUnitHostConnection(t, hostAgentClientHandlers{})
	lane.stream = unitStream(conn)
	lane.usedAt = time.Now().Add(-time.Minute)
	busy, err := client.lane(clientKey{host: "busy"})
	require.NoError(t, err)
	busy.mu.Lock()
	defer busy.mu.Unlock()
	select {
	case <-closed:
	case <-time.After(6 * time.Second):
		t.Fatal("idle stream was retained")
	}
}

func TestInvalidRuntimePathsFailAllLifecycleOperations(t *testing.T) {
	isolatedRuntime(t)
	t.Setenv("XDG_RUNTIME_DIR", "relative")
	require.Error(t, ServeLocal(context.Background(), NewServer(ServerOptions{})))
	_, err := Start(context.Background())
	require.Error(t, err)
	require.Error(t, Stop(context.Background()))
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	system.mkdirAll = func(string, os.FileMode) error { return errors.New("directory unavailable") }
	_, err = Start(context.Background())
	require.Error(t, err)
	require.Error(t, retireStoppedSocket("relative", io.ErrClosedPipe))
}

func TestContextOnlyConnIgnoresDeadlines(t *testing.T) {
	conn := contextOnlyConn{}
	require.NoError(t, conn.SetDeadline(time.Now()))
	require.NoError(t, conn.SetReadDeadline(time.Now()))
	require.NoError(t, conn.SetWriteDeadline(time.Now()))
}

func TestOpenConnectionReportsHelloFailureAndInvalidClock(t *testing.T) {
	invalidTime := &timestamppb.Timestamp{Seconds: -62135596801}
	for _, test := range []struct {
		hello func(context.Context, *hostagentpb.HelloRequest) (*hostagentpb.HelloResponse, error)
		name  string
	}{
		{name: "rpc failure", hello: func(context.Context, *hostagentpb.HelloRequest) (*hostagentpb.HelloResponse, error) {
			return nil, io.ErrClosedPipe
		}},
		{name: "invalid clock", hello: func(context.Context, *hostagentpb.HelloRequest) (*hostagentpb.HelloResponse, error) {
			return &hostagentpb.HelloResponse{Protocol: Protocol, ServerTime: invalidTime}, nil
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			address := serveHostAgentRPCs(t, hostAgentRPCHandlers{hello: test.hello})
			client := &Client{currentProtocol: Protocol, dial: dialTCPTestServer(address)}
			_, err := client.openConnection(context.Background(), "remote", "/runtime/demo/agent.sock")
			require.ErrorContains(t, err, "agent hello")
		})
	}
}

func TestConnectionForJoinsConcurrentlyOpenedConnection(t *testing.T) {
	server := NewServer(ServerOptions{Collect: func(context.Context, bool) domainagent.Observation {
		return staticObservation{result: domainagent.HostResult{Status: domainagent.HostOK}}
	}})
	address, _ := serveGRPCTestServer(t, server)
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	client := NewClient(fixedStartTool(), nil)
	client.dial = func(ctx context.Context, h host.Host, path string) (net.Conn, error) {
		once.Do(func() { close(started) })
		<-release
		return dialTCPTestServer(address)(ctx, h, path)
	}
	defer client.Close()
	type connectionResult struct {
		conn *hostConnection
		err  error
	}
	result := make(chan connectionResult, 1)
	go func() {
		conn, err := client.connectionFor(context.Background(), "remote", "/runtime/demo/agent.sock")
		result <- connectionResult{conn: conn, err: err}
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("the concurrent dial did not start")
	}
	current := unitHostConnection(t, hostAgentClientHandlers{})
	client.connMu.Lock()
	client.connections["remote"] = current
	client.connMu.Unlock()
	close(release)
	select {
	case opened := <-result:
		require.NoError(t, opened.err)
		require.Same(t, current, opened.conn)
	case <-time.After(2 * time.Second):
		t.Fatal("connectionFor did not join the current connection")
	}
}

func TestNewStreamReportsSubscribeAndHeaderFailures(t *testing.T) {
	for _, test := range []struct {
		subscribe func(
			context.Context, *hostagentpb.SubscribeRequest, ...grpc.CallOption,
		) (hostagentpb.HostAgent_SubscribeClient, error)
		name string
	}{
		{name: "subscribe", subscribe: func(context.Context, *hostagentpb.SubscribeRequest,
			...grpc.CallOption) (hostagentpb.HostAgent_SubscribeClient, error) {
			return nil, io.ErrClosedPipe
		}},
		{name: "header", subscribe: func(context.Context, *hostagentpb.SubscribeRequest,
			...grpc.CallOption) (hostagentpb.HostAgent_SubscribeClient, error) {
			return testSubscribeClient{headerErr: io.ErrClosedPipe}, nil
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			conn := unitHostConnection(t, hostAgentClientHandlers{subscribe: test.subscribe})
			require.True(t, conn.acquire())
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			_, err := newStream(ctx, conn, "remote", false)
			cancel()
			conn.release()
			require.ErrorContains(t, err, "subscribe agent")
		})
	}
}

func TestObserveReleasesConnectionWhenSubscribeFails(t *testing.T) {
	subscribeStarted := make(chan struct{})
	address := serveHostAgentRPCs(t, hostAgentRPCHandlers{
		hello: func(context.Context, *hostagentpb.HelloRequest) (*hostagentpb.HelloResponse, error) {
			return &hostagentpb.HelloResponse{Protocol: Protocol, ServerTime: timestamppb.Now()}, nil
		},
		subscribe: func(_ *hostagentpb.SubscribeRequest, stream hostagentpb.HostAgent_SubscribeServer) error {
			close(subscribeStarted)
			<-stream.Context().Done()
			return nil
		},
	})
	client := NewClient(fixedStartTool(), dialTCPTestServer(address))
	defer client.Close()
	ctx, cancel := context.WithCancel(context.Background())
	observed := make(chan error, 1)
	go func() {
		_, _, err := client.Observe(ctx, "remote", false)
		observed <- err
	}()
	select {
	case <-subscribeStarted:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("observation did not reach Subscribe")
	}
	cancel()
	var err error
	select {
	case err = <-observed:
	case <-time.After(2 * time.Second):
		t.Fatal("canceling Subscribe did not finish the observation")
	}
	require.ErrorContains(t, err, "subscribe agent")
	client.connMu.Lock()
	conn := client.connections["remote"]
	client.connMu.Unlock()
	require.NotNil(t, conn)
	conn.mu.Lock()
	closed := conn.closed
	conn.mu.Unlock()
	require.True(t, closed, "a failed subscription must release its freshly opened connection")
}
