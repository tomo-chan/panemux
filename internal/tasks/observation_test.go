package tasks

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"panemux/internal/agent"
)

func TestHostSnapshotDetectsBoardAgentsInTheSameCollection(t *testing.T) {
	calls := 0
	svc := New(Options{RunLocal: func(_ context.Context, script string) ([]byte, error) {
		if script != collectScript {
			return nil, nil
		}
		calls++
		return fullOutput("::panemux-tasks v2", "::now 1000",
			"::section ps", "10 1 sh", "11 10 gemini", "12 11 opencode", "20 1 cursor-agent",
			"::section tmux", "10 work", "::section env", "20 plain",
			"::end"), nil
	}})
	t.Cleanup(svc.Close)
	result, _ := svc.CollectHostSnapshot(context.Background(), "")
	require.Equal(t, HostOK, result.Status)
	assert.Equal(t, 1, calls)
	require.Len(t, result.BoardAgents, 3)
	assert.Equal(t, agent.Gemini, result.BoardAgents[0].Agent)
	assert.Equal(t, "work", result.BoardAgents[0].Location.TmuxSession)
	assert.Equal(t, agent.OpenCode, result.BoardAgents[1].Agent)
	assert.Equal(t, "plain", result.BoardAgents[2].Location.PaneID)
	assert.True(t, strings.Contains(collectScript, "cursor-agent"), "board-only agents must enter the env probe")
}
