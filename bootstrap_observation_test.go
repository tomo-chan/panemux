package main

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"panemux/internal/agent"
	"panemux/internal/board"
	"panemux/internal/session"
	"panemux/internal/tasks"
)

func TestBoardProjectionUsesHostSnapshotWithoutPaneDetection(t *testing.T) {
	for _, kind := range []tasks.LocationKind{tasks.LocationOutside, tasks.LocationTmux} {
		t.Run(string(kind), func(t *testing.T) {
			manager := session.NewManager()
			sess := &fakeAgentSession{id: "pane", detectErr: errors.New("pane detection must not run")}
			manager.Add(sess)
			location := tasks.Location{Kind: kind, PaneID: "pane", TmuxSession: "work"}
			cache := board.NewBoardCache()
			cache.SyncParticipation(map[string]string{"pane": "ssh:dev"})
			watcher := newBootstrapWatcher(bootstrapWatcherConfig{
				Manager: manager, PaneHosts: map[string]string{"pane": "ssh:dev"}, Team: "panemux",
				PaneLocation: func(string) tasks.Location { return location }, Observe: cache.RecordParticipation,
				ParticipationForHost: func(string) board.Participation {
					return &fakeParticipation{present: true}
				},
			})
			watcher.ObserveHost(tasks.HostResult{Name: "dev", Status: tasks.HostOK, BoardAgents: []tasks.BoardAgent{
				{Agent: agent.Gemini, PID: 10, Location: location},
				{Agent: agent.OpenCode, PID: 20, Location: location},
			}})
			watcher.pollOnce(context.Background())
			require.Equal(t, "opencode", cache.ParticipationSnapshot()["pane"].AgentType)
			assert.Empty(t, sess.writes)
			watcher.ObserveHost(tasks.HostResult{Name: "dev", Status: tasks.HostOK})
			watcher.pollOnce(context.Background())
			assert.Empty(t, cache.ParticipationSnapshot()["pane"].AgentType)
		})
	}
}

func TestConfiguredTmuxPaneUsesSharedDetectionAndClearsOnHostFailure(t *testing.T) {
	isolatedHome(t)
	pane := paneConfig("pane")
	pane.Type, pane.TmuxSession = "tmux", "work"
	manager := session.NewManager()
	manager.Add(&fakeAgentSession{id: "pane", detectErr: errors.New("pane detection must not run")})
	cache, _, watcher := setupTestBoard(t, boardEnabledConfig(pane), manager)
	watcher.ObserveHost(tasks.HostResult{Status: tasks.HostOK, BoardAgents: []tasks.BoardAgent{
		{Agent: agent.Codex, PID: 10, Location: tasks.Location{Kind: tasks.LocationTmux, TmuxSession: "work"}},
	}})
	watcher.pollOnce(context.Background())
	require.Equal(t, "codex", cache.ParticipationSnapshot()["pane"].AgentType)
	watcher.ObserveHost(tasks.HostResult{Status: tasks.HostError})
	watcher.pollOnce(context.Background())
	assert.Empty(t, cache.ParticipationSnapshot()["pane"].AgentType)
}

func TestBoardConnectingObservationIsUndetectedWithoutWarning(t *testing.T) {
	watcher := newBootstrapWatcher(bootstrapWatcherConfig{
		PaneLocation: func(string) tasks.Location { return tasks.Location{} },
	})
	watcher.ObserveHost(tasks.HostResult{Status: tasks.HostConnecting})
	id, detected, err := watcher.detectedAgent("pane", boardHostIDLocal)
	assert.NoError(t, err)
	assert.False(t, detected)
	assert.Empty(t, id)
}
