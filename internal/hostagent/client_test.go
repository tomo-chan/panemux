package hostagent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/timestamppb"

	domainagent "panemux/internal/domain/agent"
	"panemux/internal/host"
	"panemux/internal/hostagent/hostagentpb"
)

func dialTCPTestServer(address string) func(context.Context, host.Host, string) (net.Conn, error) {
	return func(ctx context.Context, _ host.Host, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", address)
	}
}

func TestClientDetectsRPCStallAndProtocolMismatch(t *testing.T) {
	for _, test := range []struct {
		want     error
		name     string
		protocol int32
	}{
		{name: "mismatch", protocol: Protocol + 1, want: ErrProtocol},
		{name: "stalled", protocol: Protocol, want: context.DeadlineExceeded},
	} {
		t.Run(test.name, func(t *testing.T) {
			address := serveHostAgentRPCs(t, hostAgentRPCHandlers{
				hello: func(context.Context, *hostagentpb.HelloRequest) (*hostagentpb.HelloResponse, error) {
					return &hostagentpb.HelloResponse{Protocol: test.protocol, ServerTime: timestamppb.Now()}, nil
				},
				subscribe: func(_ *hostagentpb.SubscribeRequest, stream hostagentpb.HostAgent_SubscribeServer) error {
					if err := stream.SendHeader(metadata.MD{}); err != nil {
						return err
					}
					<-stream.Context().Done()
					return nil
				},
				ping: func(ctx context.Context, _ *hostagentpb.PingRequest) (*hostagentpb.Pong, error) {
					<-ctx.Done()
					return nil, ctx.Err()
				},
			})
			client := NewClient(fixedStartTool(), dialTCPTestServer(address))
			defer client.Close()
			conn, err := client.openConnection(context.Background(), "remote", "/runtime/demo/agent.sock")
			if test.protocol != Protocol {
				if test.want == context.DeadlineExceeded {
					require.ErrorContains(t, err, context.DeadlineExceeded.Error())
				} else {
					require.ErrorIs(t, err, test.want)
				}
				return
			}
			require.NoError(t, err)
			require.True(t, conn.acquire())
			streamCtx, cancelStream := context.WithTimeout(context.Background(), time.Second)
			stream, err := newStream(streamCtx, conn, "remote", false)
			cancelStream()
			if err != nil {
				conn.release()
			}
			require.NoError(t, err)
			defer stream.close()
			shortenPing(t, 30*time.Millisecond)
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			_, err = stream.observe(ctx)
			if test.want == context.DeadlineExceeded {
				require.ErrorContains(t, err, context.DeadlineExceeded.Error())
			} else {
				require.ErrorIs(t, err, test.want)
			}
		})
	}
}

func TestClientPreservesMetadataAndReusesThenInvalidatesConnection(t *testing.T) {
	collected := time.Now().Add(-time.Minute).Truncate(time.Second)
	started := collected.Add(-time.Minute)
	observation := staticObservation{
		collectedAt: &collected,
		result: domainagent.HostResult{Status: domainagent.HostOK, CollectedAt: &collected,
			UnreadableStateFiles: []domainagent.UnreadableStateFile{{File: "state.json", SourceName: "state-source"}}},
		tasks: []domainagent.Task{{ID: "task", StartedAt: &started, Log: &domainagent.LogVersion{Size: 99}}},
	}
	server := NewServer(ServerOptions{Collect: func(context.Context, bool) domainagent.Observation {
		return observation
	}, Interval: time.Hour})
	address, _ := serveGRPCTestServer(t, server)
	starts := 0
	tool := NewTool(inputFunc(func(_ context.Context, _ host.Host, script string, in io.Reader,
		args ...string) ([]byte, error) {
		if script == startScript {
			starts++
		}
		return grpcAgentInput("/runtime/demo/agent.sock")(nil, "", script, in, args...)
	}), Source{})
	client := NewClient(tool, dialTCPTestServer(address))
	defer client.Close()
	for range 2 {
		result, list, err := client.Observe(context.Background(), "remote", false)
		require.NoError(t, err)
		require.Equal(t, "remote", result.Name)
		require.Equal(t, "state-source", result.UnreadableStateFiles[0].SourceName)
		require.Len(t, list, 1)
		require.EqualValues(t, 99, list[0].Log.Size)
		require.WithinDuration(t, started, *list[0].StartedAt, 10*time.Millisecond)
	}
	require.Equal(t, 1, starts)
	client.Forget("remote")
	_, _, err := client.Observe(context.Background(), "remote", false)
	require.NoError(t, err)
	require.Equal(t, 2, starts)
	client.Invalidate("remote")
	client.Close()
	_, _, err = client.Observe(context.Background(), "remote", false)
	require.Error(t, err)
}

func TestClientFallsBackWithoutRepeatedStart(t *testing.T) {
	calls := 0
	tool := NewTool(inputFunc(func(context.Context, host.Host, string, io.Reader, ...string) ([]byte, error) {
		calls++
		return nil, errors.New("not installed")
	}), Source{})
	client := NewClient(tool, nil)
	defer client.Close()
	for range 2 {
		_, _, err := client.Observe(context.Background(), "remote", false)
		require.Error(t, err)
	}
	require.Equal(t, 1, calls)
}

func TestFullAndLiveLanesShareOneHostConnection(t *testing.T) {
	observation := staticObservation{result: domainagent.HostResult{Status: domainagent.HostOK}}
	server := NewServer(ServerOptions{Collect: func(context.Context, bool) domainagent.Observation {
		return observation
	}})
	address, _ := serveGRPCTestServer(t, server)
	dials := 0
	client := NewClient(fixedStartTool(), func(ctx context.Context, h host.Host, path string) (net.Conn, error) {
		dials++
		return dialTCPTestServer(address)(ctx, h, path)
	})
	defer client.Close()
	for _, full := range []bool{false, true} {
		_, _, err := client.Observe(context.Background(), "remote", full)
		require.NoError(t, err)
	}
	require.Equal(t, 1, dials)
	client.connMu.Lock()
	connections := len(client.connections)
	client.connMu.Unlock()
	require.Equal(t, 1, connections)
}

func TestStartPreflightAppliesProtocolVersionRules(t *testing.T) {
	require.Equal(t, firstGRPCProtocol, Protocol,
		"the current protocol is still the first gRPC protocol; update these current-version cases when it moves")
	for _, test := range []struct {
		name     string
		protocol int
		accept   bool
	}{
		{name: "N", protocol: Protocol, accept: true},
		{name: "N-1 below the first gRPC protocol", protocol: Protocol - 1},
		{name: "v2 SSH exec fallback", protocol: 2},
		{name: "before the SSH exec fallback", protocol: 1},
		{name: "N+1", protocol: Protocol + 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			started := false
			tool := NewTool(inputFunc(func(_ context.Context, _ host.Host, script string, _ io.Reader,
				_ ...string) ([]byte, error) {
				switch script {
				case checkScript:
					return fmt.Appendf(nil, "::panemux-agent\n{\"version\":\"dev\",\"protocol\":%d}", test.protocol), nil
				case startScript:
					started = true
					return []byte("::panemux-agent\n{\"socket\":\"/runtime/demo/agent.sock\"}"), nil
				default:
					return nil, errors.New("unexpected script")
				}
			}), Source{})
			path, err := tool.start(context.Background(), "remote")
			if test.accept {
				require.NoError(t, err)
				require.Equal(t, "/runtime/demo/agent.sock", path)
				require.True(t, started)
				return
			}
			require.ErrorIs(t, err, ErrProtocol)
			require.False(t, started, "an incompatible or exec-fallback agent must not be started for gRPC")
		})
	}
}

func TestSubscriptionIDSurvivesProcessCounterReset(t *testing.T) {
	ids := make(chan string, 2)
	rpc := hostAgentClientHandlers{subscribe: func(
		_ context.Context, req *hostagentpb.SubscribeRequest, _ ...grpc.CallOption,
	) (hostagentpb.HostAgent_SubscribeClient, error) {
		ids <- req.GetSubscriptionId()
		return testSubscribeClient{}, nil
	}}
	conn := unitHostConnection(t, rpc)
	open := func() {
		require.True(t, conn.acquire())
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		stream, err := newStream(ctx, conn, "remote", false)
		cancel()
		require.NoError(t, err)
		stream.close()
	}

	subscriptionSequence.Store(0)
	open()
	firstID := <-ids
	subscriptionSequence.Store(0)
	open()
	secondID := <-ids
	require.NotEqual(t, firstID, secondID)
}
