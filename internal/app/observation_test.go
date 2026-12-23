package app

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
	svc := newTestService(testOptions{RunLocal: func(_ context.Context, script string) ([]byte, error) {
		if script != collectScript {
			return nil, nil
		}
		calls++
		return fullOutput("::panemux-tasks v2", "::now 1000",
			"::section ps", "10 1 sh", "11 10 gemini", "12 11 opencode", "13 12 agy-beta", "20 1 cursor-agent", "21 1 devin",
			"::section tmux", "10 1:1 work", "::section env", "20 plain", "21 devin-pane",
			"::end"), nil
	}})
	t.Cleanup(svc.Close)
	result, _ := svc.CollectHostSnapshot(context.Background(), "")
	require.Equal(t, HostOK, result.Status)
	assert.Equal(t, 1, calls)
	require.Len(t, result.BoardAgents, 5)
	assert.Equal(t, agent.Gemini, result.BoardAgents[0].Agent)
	assert.Equal(t, "work", result.BoardAgents[0].Location.TmuxSession)
	assert.Equal(t, agent.OpenCode, result.BoardAgents[1].Agent)
	assert.Equal(t, agent.ID("agy"), result.BoardAgents[2].Agent)
	assert.Equal(t, "work", result.BoardAgents[2].Location.TmuxSession)
	assert.Equal(t, agent.Cursor, result.BoardAgents[3].Agent)
	assert.Equal(t, "plain", result.BoardAgents[3].Location.PaneID)
	assert.Equal(t, agent.Devin, result.BoardAgents[4].Agent)
	assert.Equal(t, "devin-pane", result.BoardAgents[4].Location.PaneID)
	assert.True(t, strings.Contains(collectScript, "agy"), "agy must enter the env probe")
	assert.True(t, strings.Contains(collectScript, "cursor-agent"), "board-only agents must enter the env probe")
	assert.True(t, strings.Contains(collectScript, "devin"), "devin must enter the env probe")
}

func TestHostSnapshotUsesAgyStructuredBoardRule(t *testing.T) {
	svc := newTestService(testOptions{RunLocal: func(context.Context, string) ([]byte, error) {
		return fullOutput("::panemux-tasks v2", "::now 1000", "::section ps",
			"10 1 sh", "11 10 agy server", "12 10 agy server run", "13 10 agy login",
			"14 10 agy -i help", "15 10 agy --model agents", "16 10 agy --project x agents",
			"17 10 agy agentview", "18 10 agy -- acp", "19 10 agy agentview server",
			"20 10 agy agentview login", "21 10 agy agentview logout", "22 10 agy --model x server",
			"23 10 agy -- server",
			"::section tmux", "10 1:1 work", "::end"), nil
	}})
	t.Cleanup(svc.Close)

	result, _ := svc.CollectHostSnapshot(context.Background(), "")
	require.Equal(t, HostOK, result.Status)
	require.Len(t, result.BoardAgents, 6)
	for _, detected := range result.BoardAgents {
		assert.Equal(t, agent.ID("agy"), detected.Agent)
		assert.Contains(t, []int{14, 15, 17, 19, 20, 21}, detected.PID)
	}
}

func TestHostObservationRevisionsFollowExplicitMutations(t *testing.T) {
	svc := newTestService(testOptions{Hosts: func() []string { return []string{"dev"} }})
	t.Cleanup(svc.Close)
	assert.Zero(t, svc.ObservationRevision("dev"))
	assert.Zero(t, svc.ObservationRevision(""))
	require.ErrorIs(t, svc.Reconnect("absent"), ErrUnknownHost)
	assert.Zero(t, svc.ObservationRevision("absent"))
	require.NoError(t, svc.Reconnect("dev"))
	assert.Equal(t, uint64(1), svc.ObservationRevision("dev"))
	svc.ForgetHost("dev")
	assert.Equal(t, uint64(2), svc.ObservationRevision("dev"))
	require.ErrorIs(t, svc.DismissWait(""), ErrInvalidWait)
	require.NoError(t, svc.DismissWait("answered"))
	assert.Equal(t, uint64(3), svc.ObservationRevision("dev"))
	assert.Equal(t, uint64(1), svc.ObservationRevision(""))
}

func TestHostSnapshotLimitsTmuxBoardDetectionToSelectedPane(t *testing.T) {
	svc := newTestService(testOptions{RunLocal: func(context.Context, string) ([]byte, error) {
		return fullOutput("::panemux-tasks v2", "::now 1000", "::section ps",
			"10 1 sh", "11 10 claude", "20 1 sh", "99 20 codex",
			"::section tmux", "10 1:1 work", "20 0:1 work", "::end"), nil
	}})
	t.Cleanup(svc.Close)
	result, _ := svc.CollectHostSnapshot(context.Background(), "")
	require.Equal(t, HostOK, result.Status)
	require.Len(t, result.BoardAgents, 1)
	assert.Equal(t, agent.Claude, result.BoardAgents[0].Agent)
	assert.Equal(t, "work", result.BoardAgents[0].Location.TmuxSession)
}
