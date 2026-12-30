package hostagent

import (
	"context"
	"fmt"
	"io"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	domainagent "panemux/internal/domain/agent"
	"panemux/internal/host"
	"panemux/internal/hostagent/hostagentpb"
	"panemux/internal/hosttools"
)

func TestCheckRecoversAnExternallyInstalledAgent(t *testing.T) {
	for _, version := range []string{"dev", "older"} {
		t.Run(version, func(t *testing.T) {
			starts := 0
			tool := NewTool(inputFunc(func(_ context.Context, _ host.Host, script string, _ io.Reader,
				_ ...string) ([]byte, error) {
				if script == checkScript {
					return fmt.Appendf(nil, "::panemux-agent\n{\"version\":%q,\"protocol\":%d}", version, Protocol), nil
				}
				starts++
				return []byte("::panemux-agent\n{\"socket\":\"/runtime/demo/agent.sock\"}"), nil
			}), Source{})
			tool.missing["remote"] = true
			state := tool.Check(context.Background(), "remote")
			require.Contains(t, []hosttools.Status{hosttools.Installed, hosttools.Outdated}, state.Status)
			path, err := tool.start(context.Background(), "remote")
			require.NoError(t, err)
			require.Equal(t, "/runtime/demo/agent.sock", path)
			require.Equal(t, 1, starts)
			tool.stopped["remote"] = true
			tool.Check(context.Background(), "remote")
			require.False(t, tool.enabled("remote"))
		})
	}
}

func TestPongFreshnessBelongsToTheDeliveredState(t *testing.T) {
	first := taskObservation(t, false)
	second := taskObservationAt(t, time.Now().Add(time.Hour), "changed")
	require.True(t, second.CollectedAt().After(*first.CollectedAt()))
	require.NotEqual(t, observationMessage(first, "remote").Tasks, observationMessage(second, "remote").Tasks)
	server := NewServer(ServerOptions{Collect: func(context.Context, bool) domainagent.Observation { return first },
		Interval: time.Hour})
	address, _ := serveGRPCTestServer(t, server)
	rpc := hostagentpb.NewHostAgentClient(grpcTestConn(t, address))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	subscription, err := rpc.Subscribe(ctx, &hostagentpb.SubscribeRequest{Host: "remote", SubscriptionId: "freshness"})
	require.NoError(t, err)
	_, err = subscription.Recv()
	require.NoError(t, err)
	// The lane can finish a newer collection before this ping is served. The pong
	// still describes the snapshot delivered on this subscription.
	server.mu.Lock()
	server.lanes[0].latest = &second
	server.mu.Unlock()
	pong, err := rpc.Ping(ctx, &hostagentpb.PingRequest{Id: 1, SubscriptionId: "freshness"})
	require.NoError(t, err)
	observedAt, err := wireTime(pong.GetObservedAt())
	require.NoError(t, err)
	require.NotNil(t, observedAt)
	require.WithinDuration(t, *first.CollectedAt(), *observedAt, 0)
}

type heldSubscribeClient struct {
	hostagentpb.HostAgentClient
	hold     <-chan struct{}
	received atomic.Int32
}

func (c *heldSubscribeClient) Subscribe(
	ctx context.Context, req *hostagentpb.SubscribeRequest, opts ...grpc.CallOption,
) (hostagentpb.HostAgent_SubscribeClient, error) {
	stream, err := c.HostAgentClient.Subscribe(ctx, req, opts...)
	if err != nil {
		return nil, err
	}
	return &heldSubscribeStream{HostAgent_SubscribeClient: stream, hold: c.hold, received: &c.received}, nil
}

type heldSubscribeStream struct {
	hostagentpb.HostAgent_SubscribeClient
	hold     <-chan struct{}
	received *atomic.Int32
}

func (s *heldSubscribeStream) Recv() (*hostagentpb.Snapshot, error) {
	snapshot, err := s.HostAgent_SubscribeClient.Recv()
	if err == nil && s.received.Add(1) == 2 {
		<-s.hold
	}
	return snapshot, err
}

func TestPongWaitsForQueuedSnapshotBeforeFreshness(t *testing.T) {
	firstAt := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	secondAt := firstAt.Add(time.Minute)
	useSecond := atomic.Bool{}
	observation := func(id string, at time.Time) staticObservation {
		return staticObservation{
			collectedAt: &at,
			result:      domainagent.HostResult{Status: domainagent.HostOK, CollectedAt: &at},
			tasks:       []domainagent.Task{{ID: id, StatusSince: &at}},
		}
	}
	first := observation("first", firstAt)
	second := observation("second", secondAt)
	server := NewServer(ServerOptions{
		Interval: time.Millisecond,
		Collect: func(context.Context, bool) domainagent.Observation {
			if useSecond.Load() {
				return second
			}
			return first
		},
	})
	address, _ := serveGRPCTestServer(t, server)
	conn := directHostConnection(t, address)
	hold := make(chan struct{})
	conn.rpc = &heldSubscribeClient{HostAgentClient: conn.rpc, hold: hold}
	stream := newTestStream(t, conn, "remote", false)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	initial, err := stream.snapshot(ctx)
	require.NoError(t, err)
	require.Equal(t, "first", initial.Tasks[0].ID)

	useSecond.Store(true)
	require.Eventually(t, func() bool {
		server.mu.Lock()
		state := server.subscriptions[stream.subscriptionID]
		server.mu.Unlock()
		return state.observedAt != nil && state.observedAt.Equal(secondAt)
	}, time.Second, time.Millisecond)
	timer := time.AfterFunc(100*time.Millisecond, func() { close(hold) })
	defer timer.Stop()

	msg, err := stream.observe(ctx)
	require.NoError(t, err)
	require.NotEmpty(t, msg.Tasks)
	require.Equal(t, "second", msg.Tasks[0].ID)
}
