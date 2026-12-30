package main

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"panemux/internal/hostagent"
)

func TestMainPassesReleaseVersionAndExitStatus(t *testing.T) {
	args, stdout, exit, release := os.Args, os.Stdout, exitProcess, version
	t.Cleanup(func() { os.Args = args; os.Stdout = stdout; exitProcess = exit; version = release })
	output, err := os.CreateTemp(t.TempDir(), "version-*")
	require.NoError(t, err)
	defer output.Close()
	os.Stdout = output
	os.Args = []string{"panemux-agent", "version"}
	version = "1.2.3"
	code := -1
	exitProcess = func(status int) { code = status }
	main()
	require.Zero(t, code)
	_, err = output.Seek(0, 0)
	require.NoError(t, err)
	var result struct {
		Version  string
		Protocol int
	}
	require.NoError(t, json.NewDecoder(output).Decode(&result))
	require.Equal(t, "1.2.3", result.Version)
	require.Equal(t, hostagent.Protocol, result.Protocol)
}
