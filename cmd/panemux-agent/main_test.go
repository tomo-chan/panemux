package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"testing"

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

func TestCompetingDaemonExitCodeIsDistinctFromStartupFailure(t *testing.T) {
	require.Equal(t, 75, exitCode(fmt.Errorf("serve: %w", hostagent.ErrAlreadyRunning)))
	require.Equal(t, 1, exitCode(errors.New("bind failed")))
}
