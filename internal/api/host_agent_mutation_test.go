package api

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"panemux/internal/host"
	"panemux/internal/hosttools"

	"github.com/stretchr/testify/require"
)

type deadlineAgentTool struct {
	t      *testing.T
	calls  []string
	budget time.Duration
}

func (f *deadlineAgentTool) record(ctx context.Context, call string) {
	deadline, ok := ctx.Deadline()
	require.True(f.t, ok)
	require.WithinDuration(f.t, time.Now().Add(f.budget), deadline, 100*time.Millisecond)
	f.calls = append(f.calls, call)
}
func (f *deadlineAgentTool) Check(ctx context.Context, _ host.Host) hosttools.State {
	f.record(ctx, "check")
	return hosttools.State{Status: hosttools.Installed}
}
func (f *deadlineAgentTool) Install(ctx context.Context, _ host.Host) (hosttools.State, error) {
	f.record(ctx, agentInstallAction)
	return hosttools.State{Status: hosttools.Installed}, nil
}
func (f *deadlineAgentTool) Enable(ctx context.Context, _ host.Host) (hosttools.State, error) {
	f.record(ctx, agentEnableAction)
	return hosttools.State{Status: hosttools.Installed}, nil
}
func (f *deadlineAgentTool) Stop(ctx context.Context, _ host.Host) error {
	f.record(ctx, agentStopAction)
	return nil
}
func (f *deadlineAgentTool) Remove(ctx context.Context, _ host.Host) error {
	f.record(ctx, agentRemoveAction)
	return nil
}

func TestAgentHTTPBudgetsAndStatusRefreshAfterLifecycleActions(t *testing.T) {
	for _, test := range []struct {
		action string
		calls  []string
	}{
		{"get", []string{"check"}},
		{agentInstallAction, []string{agentInstallAction}},
		{"update", []string{agentInstallAction}},
		{agentEnableAction, []string{agentEnableAction}},
		{agentStopAction, []string{agentStopAction, "check"}},
		{agentRemoveAction, []string{agentRemoveAction, "check"}},
	} {
		t.Run(test.action, func(t *testing.T) {
			tool := &deadlineAgentTool{t: t, budget: 2 * time.Minute}
			service := hosttools.New(hosttools.Options{Hosts: func() []string { return []string{"remote"} },
				Tools: map[hosttools.ID]hosttools.Tool{hosttools.AgentTool: tool}})
			defer service.Close()
			h := &Handler{hostTools: service}
			w := httptest.NewRecorder()
			if test.action == "get" {
				tool.budget = 10 * time.Second
				h.GetHostAgent(w, httptest.NewRequest("GET", "/api/hosts/agent?host=remote", nil))
			} else {
				body := `{"host":"remote","action":"` + test.action + `"}`
				h.PostHostAgent(w, httptest.NewRequest("POST", "/api/hosts/agent", strings.NewReader(body)))
			}
			require.Equal(t, 200, w.Code, w.Body.String())
			require.Equal(t, test.calls, tool.calls)
		})
	}
}
