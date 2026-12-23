package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// assertResumeScriptRunsAgent runs a composed resume script for an agent whose
// resume argument is --resume=<id>. install creates the agent's stand-in in a
// directory of its own, as a per-user install's bin directory is.
func assertResumeScriptRunsAgent(
	t *testing.T,
	paramsFor func(cwd string) launchParams,
	install func(stubHost, *testing.T) string,
	binary, sessionID, wantTmuxSession, tmuxNameRule string,
) {
	t.Helper()
	h := newStubHost(t, true, false)
	agentDir := install(h, t)
	require.NoError(t, os.Symlink(filepath.Join(agentDir, binary), filepath.Join(h.bin, binary)))
	cwd := t.TempDir()
	script, err := buildLaunchScript(paramsFor(cwd))
	require.NoError(t, err)

	require.NoError(t, parseLaunchOutput(h.run(t, script, "/bin/false")))

	assert.Equal(t, []string{"--resume=" + sessionID}, h.args(t, binary+".args"))
	assert.Equal(t, []string{cwd}, h.lines(t, binary+".pwd"))
	tmuxArgs := h.args(t, "tmux.args")
	require.GreaterOrEqual(t, len(tmuxArgs), 4)
	assert.Equal(t, wantTmuxSession, tmuxArgs[3], tmuxNameRule)
	assert.Empty(t, h.leftoverFiles(t))
}
