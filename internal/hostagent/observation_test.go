package hostagent

import (
	"context"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"panemux/internal/tasks"
)

func observationFixture(t *testing.T) (func(string, bool) *stream, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	svc := tasks.New(tasks.Options{RunLocal: func(_ context.Context, script string) ([]byte, error) {
		if strings.Contains(script, "echo '::section claude/transcripts'") {
			return nil, context.DeadlineExceeded
		}
		calls.Add(1)
		return []byte(strings.Join([]string{"::panemux-tasks v2", "::now 1000",
			"::section claude/state", "::section codex/open", "::section codex/permission",
			"::section ps", "::section tmux", "::section cwd", "::section env", "::end", ""}, "\n")), nil
	}})
	t.Cleanup(svc.Close)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	server := NewServer(ServerOptions{Collect: svc.ReadLocalObservation, Interval: 20 * time.Millisecond})
	go func() { done <- server.Serve(ctx, listener) }()
	t.Cleanup(func() { cancel(); require.NoError(t, <-done) })
	connect := func(host string, full bool) *stream {
		conn, dialErr := net.Dial("tcp", listener.Addr().String())
		require.NoError(t, dialErr)
		stream, streamErr := newStream(ctx, conn, host, full)
		require.NoError(t, streamErr)
		t.Cleanup(stream.close)
		return stream
	}
	return connect, &calls
}

func TestSharedObservationPushesChangesAndIsolatesFullFailure(t *testing.T) {
	connect, calls := observationFixture(t)
	ctx := context.Background()
	a, b := connect("alpha", false), connect("beta", false)
	callCtx, stop := context.WithTimeout(ctx, time.Second)
	defer stop()
	first, err := a.observe(callCtx)
	require.NoError(t, err)
	require.Equal(t, tasks.HostOK, first.Host.Status)
	second, err := b.observe(callCtx)
	require.NoError(t, err)
	require.Equal(t, "beta", second.Host.Name)
	require.EqualValues(t, 1, calls.Load(), "subscribers must share the initial collection")
	a.close()
	b.mu.Lock()
	initial := b.latest
	b.mu.Unlock()
	require.Eventually(t, func() bool { return calls.Load() >= 3 }, time.Second, time.Millisecond)
	_, err = b.observe(callCtx)
	require.NoError(t, err)
	b.mu.Lock()
	unchanged := b.latest
	b.mu.Unlock()
	require.Same(t, initial, unchanged, "unchanged state must not be pushed again")
	full := connect("beta", true)
	failed, err := full.observe(callCtx)
	require.NoError(t, err)
	require.Equal(t, tasks.HostError, failed.Host.Status)
	live, err := b.observe(callCtx)
	require.NoError(t, err)
	require.Equal(t, tasks.HostOK, live.Host.Status)
}
