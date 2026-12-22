package api

import (
	"context"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"maps"
	"net/http"
	"net/http/httptest"
	"panemux/internal/config"
	"panemux/internal/session"
	"panemux/internal/taskevents"
	"panemux/internal/tasks"
	"strings"
	"testing"
	"time"
)

func TestPublisherRestReadForgetsRemovedHostSummaryTasks(t *testing.T) {
	cfg := defaultTestConfig()
	cfg.SSHConnections = map[string]config.SSHConnection{"removed": {Host: "removed.invalid"}}
	h := NewHandler(cfg, session.NewManager())
	useTaskRecords(t, h)
	t.Cleanup(h.Close)
	h.SetTaskService(composedTaskService(
		tasks.Options{Hosts: h.taskHostNames},
		func(string) (tasks.Conn, error) { return &stubTaskConn{output: summaryCollection()}, nil },
		func(context.Context, string) ([]byte, error) { return taskCollection("local", ""), nil },
		nil,
	))
	require.Eventually(t, func() bool {
		result, _ := h.tasks.CollectHostSnapshot(context.Background(), "removed")
		return result.Status == tasks.HostOK
	}, time.Second, time.Millisecond)
	_, err := h.tasks.RequestSummary("removed", "idle-s")
	require.NoError(t, err)
	p := taskevents.New(h.TaskEventSource(), taskevents.Options{Interval: time.Hour})
	t.Cleanup(func() { p.Close(); p.Wait() })
	h.SetTaskObservation(p.Collect)
	h.cfgMu.Lock()
	// Replaced, never changed in place: a summary goroutine may be ranging over it.
	next := maps.Clone(cfg.SSHConnections)
	delete(next, "removed")
	cfg.SSHConnections = next
	h.cfgMu.Unlock()
	getTasks(t, h)
	_, err = h.tasks.RequestSummary("removed", "idle-s")
	assert.ErrorIs(t, err, tasks.ErrNoSummaryTask)
}

func TestTaskRefreshInvalidatesConfiguredHostObservations(t *testing.T) {
	h := NewHandler(defaultTestConfig(), session.NewManager())
	useTaskRecords(t, h)
	defer h.Close()
	h.SetTaskObservation(func(context.Context) tasks.Snapshot { return tasks.Snapshot{} })
	before := h.tasks.ObservationRevision("")
	w := httptest.NewRecorder()
	h.GetTasks(w, httptest.NewRequest(http.MethodGet, "/api/tasks?refresh=1", nil))
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, before+1, h.tasks.ObservationRevision(""))
}

func TestTaskEventSourceUsesLightweightScript(t *testing.T) {
	h := NewHandler(defaultTestConfig(), session.NewManager())
	defer h.Close()
	h.SetTaskService(composedTaskService(tasks.Options{}, nil, func(_ context.Context, script string) ([]byte, error) {
		assert.NotContains(t, script, "::section claude/transcripts")
		assert.NotContains(t, script, "::section codex/rollouts")
		return liveTaskCollection(taskCollection("live", "")), nil
	}, nil))
	result, list := h.TaskEventSource().CollectHostLive(context.Background(), "")
	assert.Equal(t, tasks.HostOK, result.Status)
	require.Len(t, list, 1)
}

// liveTaskCollection removes stopped-session sections from a synthetic full fixture.
func liveTaskCollection(full []byte) []byte {
	var lines []string
	skip := false
	for _, line := range strings.Split(string(full), "\n") {
		if strings.HasPrefix(line, "::section ") {
			skip = line == "::section claude/transcripts" || line == "::section codex/rollouts"
		}
		if line == "::end" {
			skip = false
		}
		if !skip {
			lines = append(lines, line)
		}
	}
	return []byte(strings.Join(lines, "\n"))
}

func TestBoardObservationHostsFollowConfiguredPanes(t *testing.T) {
	cfg := defaultTestConfig()
	cfg.SSHConnections = map[string]config.SSHConnection{"used": {}, "unused": {}}
	cfg.Layout.Children = []config.LayoutChild{
		{Pane: &config.PaneConfig{ID: "local", Type: config.PaneTypeTmux}},
		{Pane: &config.PaneConfig{ID: "ssh", Type: config.PaneTypeSSH, Connection: "used"}},
		{Pane: &config.PaneConfig{ID: "tmux", Type: config.PaneTypeSSHTmux, Connection: "used"}},
		{Pane: &config.PaneConfig{ID: "absent", Type: config.PaneTypeSSH, Connection: "unconfigured"}},
	}
	h := NewHandler(cfg, session.NewManager())
	defer h.Close()
	source := h.TaskEventSource().(taskevents.BoardSource)
	assert.Equal(t, []string{"", "used"}, source.BoardHosts())
	cfg.Layout.Children = cfg.Layout.Children[1:3]
	assert.Equal(t, []string{"used"}, source.BoardHosts())
	cfg.Layout.Children = nil
	assert.Empty(t, source.BoardHosts())
}
