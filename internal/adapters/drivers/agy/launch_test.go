package agy

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const launchTestConversation = "01a0e2b9-d054-4cc2-9278-a5e25ebcc524"

func TestNewSession(t *testing.T) {
	id, tmux, err := Driver{}.NewSession(bytes.NewReader([]byte{0x0a, 0x1b, 0x2c, 0x3d}))
	require.NoError(t, err)
	assert.Empty(t, id, "agy picks its conversation ID once it runs")
	assert.Equal(t, "task-0a1b2c3d", tmux)
	assert.True(t, Driver{}.ValidNewSessionID(""))
	assert.False(t, Driver{}.ValidNewSessionID(launchTestConversation))

	_, _, err = Driver{}.NewSession(bytes.NewReader(nil))
	require.Error(t, err)
}

func TestResumeIdentity(t *testing.T) {
	assert.True(t, Driver{}.ValidResumeSessionID(launchTestConversation))
	assert.True(t, Driver{}.ValidResumeSessionID("01A0E2B9-D054-4CC2-9278-A5E25EBCC524"))
	for _, bad := range []string{"", "my-named-conversation", "a'b", "../x", "--help", launchTestConversation + "x"} {
		assert.False(t, Driver{}.ValidResumeSessionID(bad), "%q", bad)
	}
	assert.Equal(t, "task-01a0e2b9", Driver{}.TmuxSessionFor(launchTestConversation))
}

func TestLaunchFragments(t *testing.T) {
	newCommand := Driver{}.NewCommand()
	resumeCommand := Driver{}.ResumeCommand()

	assert.Contains(t, newCommand, `"--prompt-interactive=$1"`)
	assert.Contains(t, newCommand, `cd -- "$4"`)
	assert.Contains(t, resumeCommand, `"--resume=$3"`)
	assert.Contains(t, resumeCommand, `cd -- "$1"`)
	for _, command := range []string{newCommand, resumeCommand} {
		assert.NotContains(t, command, "--model")
		assert.NotContains(t, command, "--mode")
		assert.NotContains(t, command, "--effort")
		assert.NotContains(t, command, "--dangerously-skip-permissions")
		assert.NotContains(t, command, "--settings")
	}
	assert.Empty(t, Driver{}.LaunchRefusals())
	assert.Empty(t, Driver{}.ResumeRefusals())
	assert.Contains(t, Driver{}.LaunchNote(), "Antigravity CLI chooses its conversation ID")
}
