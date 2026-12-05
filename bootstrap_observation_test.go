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
