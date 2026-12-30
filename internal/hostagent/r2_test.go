package hostagent

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	domainagent "panemux/internal/domain/agent"
	"panemux/internal/host"
	"panemux/internal/hosttools"
)

func TestCheckRecoversAnExternallyInstalledAgent(t *testing.T) {
	for _, version := range []string{"dev", "older"} {
		t.Run(version, func(t *testing.T) {
			starts := 0
			tool := NewTool(inputFunc(func(_ context.Context, _ host.Host, script string, _ io.Reader,
				_ ...string) ([]byte, error) {
				if script == checkScript {
					return []byte("::panemux-agent\n{\"version\":\"" + version + "\",\"protocol\":3}"), nil
				}
				starts++
				return []byte("::panemux-agent\n{\"socket\":\"/runtime/demo/agent.sock\"}"), nil
			}), Source{})
			tool.missing[stateKey("remote", "test-endpoint")] = true
			state := tool.Check(context.Background(), "remote")
			require.Contains(t, []hosttools.Status{hosttools.Installed, hosttools.Outdated}, state.Status)
			path, err := tool.start(context.Background(), "remote")
			require.NoError(t, err)
			require.Equal(t, "/runtime/demo/agent.sock", path)
			require.Equal(t, 1, starts)
			tool.stopped[stateKey("remote", "test-endpoint")] = true
			tool.Check(context.Background(), "remote")
			require.False(t, tool.enabled(stateKey("remote", "test-endpoint")))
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
	local, peer := net.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); server.serveClient(ctx, local, func() {}) }()
	defer func() { cancel(); peer.Close(); <-done; server.collectors.Wait() }()
	scanner := bufio.NewScanner(peer)
	_, err := scanMessage(scanner)
	require.NoError(t, err)
	enc := json.NewEncoder(peer)
	require.NoError(t, enc.Encode(Request{Op: opSubscribe, Host: "remote"}))
	snapshot, err := scanMessage(scanner)
	require.NoError(t, err)
	require.Equal(t, opSnapshot, snapshot.Op)
	// The lane can finish a newer collection before this connection consumes it.
	server.mu.Lock()
	server.lanes[0].latest = &second
	server.mu.Unlock()
	require.NoError(t, enc.Encode(Request{Op: opPing, ID: 1}))
	pong, err := scanMessage(scanner)
	require.NoError(t, err)
	require.Equal(t, opPong, pong.Op)
	require.NotNil(t, pong.ObservedAt)
	require.WithinDuration(t, *first.CollectedAt(), *pong.ObservedAt, 0)
}
