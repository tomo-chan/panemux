package main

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
	"panemux/internal/hostagent"
)

func TestCommandVersionAndFailures(t *testing.T) {
	args, output := os.Args, os.Stdout
	t.Cleanup(func() { os.Args = args; os.Stdout = output })
	reader, writer, err := os.Pipe()
	require.NoError(t, err)
	defer reader.Close()
	os.Args = []string{"panemux-agent", "version"}
	os.Stdout = writer
	require.NoError(t, run())
	require.NoError(t, writer.Close())
	data, err := io.ReadAll(reader)
	require.NoError(t, err)
	var result struct {
		Version  string
		Protocol int
	}
	require.NoError(t, json.Unmarshal(data, &result))
	require.Equal(t, "dev", result.Version)
	require.Equal(t, 2, result.Protocol)
	os.Stdout = output
	for _, args := range [][]string{{"panemux-agent"}, {"panemux-agent", "unknown"},
		{"panemux-agent", "start"}, {"panemux-agent", "stop"}, {"panemux-agent", "__serve"}} {
		os.Args = args
		t.Setenv("XDG_RUNTIME_DIR", "relative")
		require.Error(t, run())
	}
}

func TestMainReportsErrorsAndStartReturnsSocket(t *testing.T) {
	args, stdout, stderr, exit, start := os.Args, os.Stdout, os.Stderr, exitProcess, startAgent
	t.Cleanup(func() { os.Args = args; os.Stdout = stdout; os.Stderr = stderr; exitProcess = exit; startAgent = start })
	output, err := os.CreateTemp(t.TempDir(), "output-*")
	require.NoError(t, err)
	defer output.Close()
	os.Stdout = output
	os.Stderr = output
	code := 0
	exitProcess = func(got int) { code = got }
	os.Args = []string{"panemux-agent", "version"}
	main()
	require.Zero(t, code)
	os.Args = []string{"panemux-agent", "invalid"}
	main()
	require.Equal(t, 1, code)
	startAgent = func(context.Context) (string, error) { return "/runtime/demo/agent.sock", nil }
	os.Args = []string{"panemux-agent", "start"}
	require.NoError(t, run())
	_, err = output.Seek(0, 0)
	require.NoError(t, err)
	data, err := io.ReadAll(output)
	require.NoError(t, err)
	require.Contains(t, string(data), "unknown agent operation")
	require.Contains(t, string(data), "/runtime/demo/agent.sock")
}

func TestCompetingDaemonExitCodeIsDistinctFromStartupFailure(t *testing.T) {
	require.Equal(t, 75, exitCode(fmt.Errorf("serve: %w", hostagent.ErrAlreadyRunning)))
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
		require.ErrorIs(t, run(), failure)
	}
}
