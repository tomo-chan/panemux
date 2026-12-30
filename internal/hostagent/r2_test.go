package hostagent

import (
	"context"
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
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
