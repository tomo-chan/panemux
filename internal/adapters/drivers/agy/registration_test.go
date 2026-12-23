package agy

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRegistrationDeclaresDetectionAndBoardOnly(t *testing.T) {
	registration := Registration()

	assert.Equal(t, AgentID, registration.ID)
	assert.Equal(t, "Antigravity CLI", registration.DisplayName)
	assert.Empty(t, registration.Aliases)

	require.NotNil(t, registration.Board)
	assert.Equal(t, []string{AgentID, AgentID + "-*"}, registration.Board.Patterns)
	assert.Equal(t, []string{
		"-p", "--print", "--prompt",
		"acp", "agent", "agents", "changelog", "conversations", "help", "install",
		"mcp", "mic-serve", "models", "plugin", "plugins", "remote-control", "update", "usage",
	}, registration.Board.ExcludeTokens)
	assert.Equal(t, "interactive process rules checked 2026-12", registration.Board.VerifiedWith)
	assert.Equal(t, "antigravity", registration.Board.AgmsgType)

	require.NotNil(t, registration.Task)
	assert.True(t, registration.Task.Process("agy-beta", ""))
	assert.True(t, registration.Task.Interactive("agy --mode plan", ""))
	assert.False(t, registration.Task.Interactive("agy -p write tests", ""))
	assert.True(t, registration.Task.CaseSensitiveNames)
	assert.Equal(t, "interactive process rules checked 2026-12", registration.Task.VerifiedWith)

	assert.Nil(t, registration.Collection)
	assert.Nil(t, registration.Launch)
	assert.Nil(t, registration.Resume)
	assert.Nil(t, registration.SummarySource)
	assert.Nil(t, registration.SummaryRunner)
	assert.Nil(t, registration.WorkdirResolver)
	assert.False(t, registration.Workdir)
}
