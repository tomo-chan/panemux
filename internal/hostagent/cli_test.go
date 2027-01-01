package hostagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"panemux/internal/homedir"
	"panemux/internal/relay"
)

func TestCommandVersionAndFailures(t *testing.T) {
	args, output := os.Args, os.Stdout
	t.Cleanup(func() { os.Args = args; os.Stdout = output })
	reader, writer, err := os.Pipe()
	require.NoError(t, err)
	defer reader.Close()
	os.Args = []string{"panemux-agent", "version"}
	os.Stdout = writer
	require.NoError(t, runCommand("dev"))
	require.NoError(t, writer.Close())
	data, err := io.ReadAll(reader)
	require.NoError(t, err)
	var result struct {
		Version  string
		Protocol int
	}
	require.NoError(t, json.Unmarshal(data, &result))
	require.Equal(t, "dev", result.Version)
	require.Equal(t, Protocol, result.Protocol)
	os.Stdout = output
	for _, args := range [][]string{{"panemux-agent"}, {"panemux-agent", "unknown"},
		{"panemux-agent", "start"}, {"panemux-agent", "stop"}, {"panemux-agent", "__serve"}} {
		os.Args = args
		t.Setenv("XDG_RUNTIME_DIR", "relative")
		require.Error(t, runCommand("dev"))
	}
}

func TestMainReportsErrorsAndStartReturnsSocket(t *testing.T) {
	args, stdout, stderr, start := os.Args, os.Stdout, os.Stderr, startAgent
	t.Cleanup(func() { os.Args = args; os.Stdout = stdout; os.Stderr = stderr; startAgent = start })
	output, err := os.CreateTemp(t.TempDir(), "output-*")
	require.NoError(t, err)
	defer output.Close()
	os.Stdout = output
	os.Stderr = output
	os.Args = []string{"panemux-agent", "version"}
	require.Zero(t, RunCommand("dev"))
	os.Args = []string{"panemux-agent", "invalid"}
	require.Equal(t, 1, RunCommand("dev"))
	startAgent = func(context.Context) (string, error) { return "/runtime/demo/agent.sock", nil }
	os.Args = []string{"panemux-agent", "start"}
	require.NoError(t, runCommand("dev"))
	_, err = output.Seek(0, 0)
	require.NoError(t, err)
	data, err := io.ReadAll(output)
	require.NoError(t, err)
	require.Contains(t, string(data), "unknown agent operation")
	require.Contains(t, string(data), "/runtime/demo/agent.sock")
}

func TestCompetingDaemonExitCodeIsDistinctFromStartupFailure(t *testing.T) {
	require.Equal(t, 75, exitCode(fmt.Errorf("serve: %w", ErrAlreadyRunning)))
	require.Equal(t, 1, exitCode(errors.New("bind failed")))
}

func TestLifecycleCommandsHaveIndependentFiveSecondBudgets(t *testing.T) {
	args, start, stop := os.Args, startAgent, stopAgent
	t.Cleanup(func() { os.Args = args; startAgent = start; stopAgent = stop })
	failure := errors.New("operation failed")
	check := func(ctx context.Context) error {
		deadline, ok := ctx.Deadline()
		require.True(t, ok)
		require.WithinDuration(t, time.Now().Add(5*time.Second), deadline, 100*time.Millisecond)
		return failure
	}
	startAgent = func(ctx context.Context) (string, error) { return "", check(ctx) }
	stopAgent = check
	for _, command := range []string{startCommand, stopCommand} {
		os.Args = []string{"panemux-agent", command}
		require.ErrorIs(t, runCommand("dev"), failure)
	}
}

type testRelayTransportFunc func(context.Context, relay.OutgoingRow) (relay.Ack, error)

func (f testRelayTransportFunc) Deliver(ctx context.Context, row relay.OutgoingRow) (relay.Ack, error) {
	return f(ctx, row)
}

func TestAgentRelaySessionComposition(t *testing.T) {
	transport := testRelayTransportFunc(func(_ context.Context, row relay.OutgoingRow) (relay.Ack, error) {
		return relay.Ack{Seq: row.Seq, RowID: row.Row.ID}, nil
	})
	t.Run("success", func(t *testing.T) {
		t.Setenv("XDG_STATE_HOME", t.TempDir())
		session, err := agentRelaySession(context.Background(), "panemux", transport)
		require.NoError(t, err)
		require.NotNil(t, session)
	})
	t.Run("state path failure", func(t *testing.T) {
		t.Setenv("XDG_STATE_HOME", "relative-state")
		_, err := agentRelaySession(context.Background(), "panemux", transport)
		require.ErrorContains(t, err, "resolve relay outbox cursor path")
	})
	t.Run("invalid team", func(t *testing.T) {
		t.Setenv("XDG_STATE_HOME", t.TempDir())
		_, err := agentRelaySession(context.Background(), "bad/team", transport)
		require.ErrorContains(t, err, "compose relay publisher")
	})
}

func TestAgentRelayMembersDelegatesToLocalTransport(t *testing.T) {
	homedir.SetFailingForTest(t, errors.New("home unavailable"))
	_, err := agentRelayMembers(context.Background(), "panemux")
	require.ErrorContains(t, err, "home unavailable")
}
