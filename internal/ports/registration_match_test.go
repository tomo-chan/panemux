package ports

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMatchBoardUsesTheFirstMatchingProgramAndHonorsExcludes(t *testing.T) {
	regs := []AgentRegistration{
		{ID: "claude", Board: &BoardProcessRule{Patterns: []string{"claude"}, ExcludeTokens: []string{"-p"}}},
		{ID: "claude-desktop", Board: &BoardProcessRule{Patterns: []string{"claude-desktop"}}},
	}

	match, ok := MatchBoard(regs, "claude-desktop --verbose")
	require.True(t, ok)
	assert.Equal(t, "claude-desktop", match.ID)

	_, ok = MatchBoard(regs, "claude -p")
	assert.False(t, ok, "an exclude on the first matching program does not fall through")

	_, ok = MatchBoard(regs, "other --verbose")
	assert.False(t, ok)
}

func TestMatchTaskUsesInteractiveRulesAndExecutableSpellings(t *testing.T) {
	rule := TaskProcessRule{
		Process: func(command, executable string, exactArgv ...[]string) bool {
			return command == "agent run" || executable == "/opt/agent/bin/agent"
		},
		Interactive: func(command, executable string, exactArgv ...[]string) bool {
			return len(exactArgv) == 1 && len(exactArgv[0]) == 2 && exactArgv[0][1] == "run"
		},
	}
	regs := []AgentRegistration{{ID: "agent", Task: &rule}}

	match, ok := MatchTask(regs, "agent run", "", []string{"agent", "run"})
	require.True(t, ok)
	assert.Equal(t, "agent", match.ID)

	_, ok = MatchTask(regs, "agent run", "", []string{"agent", "idle"})
	assert.False(t, ok)
}
