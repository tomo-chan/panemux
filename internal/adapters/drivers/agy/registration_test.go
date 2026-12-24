package agy

import (
	"testing"

	domainagent "panemux/internal/domain/agent"
	"panemux/internal/ports"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRegistrationDeclaresDetectionBoardCollectionLaunchResumeAndWorkdir(t *testing.T) {
	registration := Registration()

	assert.Equal(t, AgentID, registration.ID)
	assert.Equal(t, "Antigravity CLI", registration.DisplayName)
	assert.Empty(t, registration.Aliases)

	require.NotNil(t, registration.Board)
	assert.Equal(t, []string{AgentID, AgentID + "-*"}, registration.Board.Patterns)
	assert.Empty(t, registration.Board.ExcludeTokens)
	require.NotNil(t, registration.Board.Interactive)
	assert.True(t, registration.Board.Interactive("agy -i help", ""))
	assert.True(t, registration.Board.Interactive("agy agentview server", ""))
	assert.False(t, registration.Board.Interactive("agy server", ""))
	assert.False(t, registration.Board.Interactive("agy --model x server", ""))
	assert.False(t, registration.Board.Interactive("agy --hub-port 4400 server", ""))
	assert.False(t, registration.Board.Interactive("agy -model x server", ""))
	assert.False(t, registration.Board.Interactive("agy -hub-port 4400 login", ""))
	assert.True(t, registration.Board.Interactive("agy -model x agentview server", ""))
	assert.Equal(t, "interactive process rules checked 2026-12", registration.Board.VerifiedWith)
	assert.Equal(t, "antigravity", registration.Board.AgmsgType)

	require.NotNil(t, registration.Task)
	assert.True(t, registration.Task.Process("agy-beta", ""))
	assert.True(t, registration.Task.Interactive("agy --mode plan", ""))
	assert.True(t, registration.Task.Interactive("agy agentview server", ""))
	assert.False(t, registration.Task.Interactive("agy -p write tests", ""))
	assert.False(t, registration.Task.Interactive("agy -- server", ""))
	assert.False(t, registration.Task.Interactive("agy --hub-port 4400 server", ""))
	assert.False(t, registration.Task.Interactive("agy -model x server", ""))
	assert.False(t, registration.Task.Interactive("agy -hub-port 4400 login", ""))
	assert.True(t, registration.Task.Interactive("agy -model x agentview server", ""))
	assert.True(t, registration.Task.CaseSensitiveNames)
	assert.Equal(t, "interactive process rules checked 2026-12", registration.Task.VerifiedWith)

	assert.NotNil(t, registration.Collection)
	assert.Equal(t, []string{AgentID}, registration.Collection.ProcessHints())
	note := registration.Collection.StateNote(ports.StateNoteInput{State: domainagent.StateRun})
	assert.Contains(t, note, "conversation")
	assert.NotNil(t, registration.Launch)
	assert.NotNil(t, registration.Resume)
	assert.NotNil(t, registration.SummarySource)
	assert.NotNil(t, registration.SummaryRunner)
	assert.NotNil(t, registration.WorkdirResolver)
	assert.True(t, registration.Workdir)
}
