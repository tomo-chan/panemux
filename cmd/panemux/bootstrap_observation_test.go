package main

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"panemux/internal/agent"
	"panemux/internal/board"
	domainagent "panemux/internal/domain/agent"
	"panemux/internal/session"
)

func TestBoardProjectionUsesHostSnapshotWithoutPaneDetection(t *testing.T) {
	for _, kind := range []domainagent.LocationKind{domainagent.LocationOutside, domainagent.LocationTmux} {
		t.Run(string(kind), func(t *testing.T) {
			manager := session.NewManager()
			sess := &fakeAgentSession{id: "pane", detectErr: errors.New("pane detection must not run")}
			manager.Add(sess)
			location := domainagent.Location{Kind: kind, PaneID: "pane", TmuxSession: "work"}
			cache := board.NewBoardCache()
			cache.SyncParticipation(map[string]string{"pane": "ssh:dev"})
			watcher := newBootstrapWatcher(bootstrapWatcherConfig{
				Manager: manager, PaneHosts: map[string]string{"pane": "ssh:dev"}, Team: "panemux",
				PaneLocation: func(string) domainagent.Location { return location }, Observe: cache.RecordParticipation,
				ParticipationForHost: func(string) board.Participation {
					return &fakeParticipation{present: true}
				},
			})
			watcher.ObserveHost(domainagent.HostResult{
				Name: "dev", Status: domainagent.HostOK,
				BoardAgents: []domainagent.BoardAgent{
					{Agent: agent.Gemini, PID: 10, Location: location},
					{Agent: agent.OpenCode, PID: 20, Location: location},
				},
			})
			watcher.pollOnce(context.Background())
			require.Equal(t, "opencode", cache.ParticipationSnapshot()["pane"].AgentType)
			assert.Empty(t, sess.writes)
			watcher.ObserveHost(domainagent.HostResult{Name: "dev", Status: domainagent.HostOK})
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
	watcher.ObserveHost(domainagent.HostResult{Status: domainagent.HostOK, BoardAgents: []domainagent.BoardAgent{
		{Agent: agent.Codex, PID: 10, Location: domainagent.Location{Kind: domainagent.LocationTmux, TmuxSession: "work"}},
	}})
	watcher.pollOnce(context.Background())
	require.Equal(t, "codex", cache.ParticipationSnapshot()["pane"].AgentType)
	watcher.ObserveHost(domainagent.HostResult{Status: domainagent.HostError})
	watcher.pollOnce(context.Background())
	assert.Empty(t, cache.ParticipationSnapshot()["pane"].AgentType)
}

func TestBoardConnectingObservationIsUndetectedWithoutWarning(t *testing.T) {
	watcher := newBootstrapWatcher(bootstrapWatcherConfig{
		PaneLocation: func(string) domainagent.Location { return domainagent.Location{} },
	})
	watcher.ObserveHost(domainagent.HostResult{Status: domainagent.HostConnecting})
	id, detected, err := watcher.detectedAgent("pane", boardHostIDLocal)
	assert.NoError(t, err)
	assert.False(t, detected)
	assert.Empty(t, id)
}
