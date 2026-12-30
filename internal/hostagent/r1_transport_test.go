package hostagent

import (
	"context"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	domainagent "panemux/internal/domain/agent"
	"panemux/internal/host"
)

func syntheticCollection(script string) []byte {
	var out strings.Builder
	out.WriteString("::panemux-tasks v2\n::now 1000\n")
	for line := range strings.Lines(script) {
		if section, ok := strings.CutPrefix(strings.TrimSpace(line), "echo '::section "); ok {
			out.WriteString("::section " + strings.TrimSuffix(strings.TrimSpace(section), "'") + "\n")
		}
	}
	out.WriteString("::end\n")
	return []byte(out.String())
}

func delayedObservationClient(t *testing.T, release <-chan struct{}) (*Client, *atomic.Int32) {
	t.Helper()
	service := newObservationTestService(func(_ context.Context, script string) ([]byte, error) {
		return syntheticCollection(script), nil
	}, nil)
	t.Cleanup(service.Close)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	server := NewServer(ServerOptions{Interval: 20 * time.Millisecond,
		Collect: func(ctx context.Context, full bool) domainagent.Observation {
			if full {
				select {
				case <-release:
				case <-ctx.Done():
				}
			}
			return service.ReadLocalObservation(ctx, full)
		}})
	go func() { done <- server.Serve(ctx, listener) }()
	t.Cleanup(func() { cancel(); require.NoError(t, <-done) })
	var starts atomic.Int32
	tool := NewTool(inputFunc(func(ctx context.Context, h host.Host, script string, in io.Reader,
		args ...string) ([]byte, error) {
		if script == startScript {
			starts.Add(1)
		}
		deadline, _ := ctx.Deadline()
		if time.Until(deadline) > time.Second {
			require.Greater(t, time.Until(deadline), 14*time.Second)
		}
		return grpcAgentInput("/runtime/demo/agent.sock")(ctx, h, script, in, args...)
	}), Source{})
	client := NewClient(tool, func(ctx context.Context, _ host.Host, _ string) (net.Conn, error) {
		deadline, _ := ctx.Deadline()
		if time.Until(deadline) > time.Second {
			require.Greater(t, time.Until(deadline), 14*time.Second)
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp", listener.Addr().String())
	})
	t.Cleanup(client.Close)
	return client, &starts
}

func TestSlowInitialSnapshotDoesNotConsumePingBudget(t *testing.T) {
	shortenPing(t, 300*time.Millisecond)
	release := make(chan struct{})
	client, starts := delayedObservationClient(t, release)
	go func() { time.Sleep(pingTimeout + 100*time.Millisecond); close(release) }()
	result, _, err := client.Observe(context.Background(), "remote", true)
	require.NoError(t, err)
	require.Equal(t, domainagent.HostOK, result.Status)
	_, _, err = client.Observe(context.Background(), "remote", true)
	require.NoError(t, err)
	require.EqualValues(t, 1, starts.Load())
}

func TestUnchangedSnapshotFreshnessFollowsCollectionNotReception(t *testing.T) {
	release := make(chan struct{})
	close(release)
	client, _ := delayedObservationClient(t, release)
	first, _, err := client.Observe(context.Background(), "remote", true)
	require.NoError(t, err)
	require.NotNil(t, first.CollectedAt)
	require.Eventually(t, func() bool {
		result, _, callErr := client.Observe(context.Background(), "remote", true)
		return callErr == nil && result.CollectedAt.After(*first.CollectedAt)
	}, 2*time.Second, 30*time.Millisecond)
}

func TestClockCorrectionDoesNotIncludeSnapshotAge(t *testing.T) {
	now := time.Now()
	collected := now.Add(-time.Hour - 10*time.Second)
	started := now.Add(-time.Hour - time.Minute)
	message := Message{
		Host:  domainagent.HostResult{CollectedAt: &collected},
		Tasks: []domainagent.Task{{StartedAt: &started}},
	}
	adjustObservationClock(&message, time.Hour)
	require.WithinDuration(t, now.Add(-time.Minute), *message.Tasks[0].StartedAt, time.Millisecond)
	require.WithinDuration(t, now.Add(-10*time.Second), *message.Host.CollectedAt, time.Millisecond)
}

func TestPendingSnapshotKeepsSubscriptionForNextObservation(t *testing.T) {
	release := make(chan struct{})
	client, starts := delayedObservationClient(t, release)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, _, err := client.Observe(ctx, "remote", true)
	require.ErrorIs(t, err, ErrSnapshotPending)
	close(release)
	result, _, err := client.Observe(context.Background(), "remote", true)
	require.NoError(t, err)
	require.Equal(t, domainagent.HostOK, result.Status)
	require.EqualValues(t, 1, starts.Load())
}

func shortenPing(t *testing.T, d time.Duration) {
	t.Helper()
	require.Equal(t, 5*time.Second, pingTimeout, "the production ping budget")
	saved := pingTimeout
	pingTimeout = d
	t.Cleanup(func() { pingTimeout = saved })
}
