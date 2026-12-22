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

func TestMatchBoardSkipsRulesAndCommandsThatCannotMatch(t *testing.T) {
	regs := []AgentRegistration{
		{ID: "no-board"},
		{ID: "wildcard", Board: &BoardProcessRule{Patterns: []string{"agent-*"}}},
		{ID: "exact", Board: &BoardProcessRule{Patterns: []string{"exact"}}},
	}

	_, ok := MatchBoard(regs, "")
	assert.False(t, ok, "a command with no program matches nothing")
	_, ok = MatchBoard(regs, "unrelated")
	assert.False(t, ok, "a registration without a board rule is skipped")

	match, ok := MatchBoard(regs, "/usr/local/bin/agent-cli --verbose")
	require.True(t, ok)
	assert.Equal(t, "wildcard", match.ID)

	match, ok = MatchBoard(regs, "/opt/exact")
	require.True(t, ok)
	assert.Equal(t, "exact", match.ID)
}
