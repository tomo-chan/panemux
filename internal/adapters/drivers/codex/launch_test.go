package codex

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewSession(t *testing.T) {
	id, tmux, err := Driver{}.NewSession(bytes.NewReader([]byte{0x0a, 0x1b, 0x2c, 0x3d}))
	require.NoError(t, err)
	assert.Empty(t, id, "codex picks its session ID once it runs")
	assert.Equal(t, "task-0a1b2c3d", tmux)
	assert.True(t, Driver{}.ValidNewSessionID(""))
	assert.False(t, Driver{}.ValidNewSessionID(codexSessionA))

	_, _, err = Driver{}.NewSession(bytes.NewReader(nil))
	require.Error(t, err)
}

func TestResumeIdentity(t *testing.T) {
	assert.True(t, Driver{}.ValidResumeSessionID(codexSessionA))
	for _, bad := range []string{"", "my-named-session", "a'b", "../x"} {
		assert.False(t, Driver{}.ValidResumeSessionID(bad), "%q", bad)
	}
	// A version 7 UUID begins with its creation time, so sessions started
	// within a minute share their first eight characters; the name takes the
	// last eight, which are random.
	assert.Equal(t, "task-5ebcc524", Driver{}.TmuxSessionFor(codexSessionA))
}

func TestLaunchFragments(t *testing.T) {
	newCommand := Driver{}.NewCommand()
	resumeCommand := Driver{}.ResumeCommand()
	for _, command := range []string{newCommand, resumeCommand} {
		assert.Contains(t, command, "--no-daemon")
		assert.Contains(t, command, "check_for_update_on_startup=false")
		assert.Contains(t, command, "error codex-too-old")
	}
	assert.Contains(t, newCommand, `-- "$1"`)
	assert.Contains(t, resumeCommand, `resume -- "$3"`)
	assert.Equal(t, map[string]string{
		"codex-too-old": "codex on the host is too old: it has no --no-daemon option",
	}, Driver{}.LaunchRefusals())
	assert.Equal(t, Driver{}.LaunchRefusals(), Driver{}.ResumeRefusals())
	assert.Contains(t, Driver{}.LaunchNote(), "Codex chooses its session ID")
}
