package api

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// assertPostTaskHoldsLabelsUntilAgentIDsKnown is the shared API contract of
// the agents that choose a session or conversation ID only once the session
// starts: labels wait in memory, the record store stays untouched, and the
// response names only the tmux session the task will be found in.
func assertPostTaskHoldsLabelsUntilAgentIDsKnown(t *testing.T, agentID, cwd, idNoun string) {
	t.Helper()
	host := &launchHost{answer: "::panemux-launch ok\n"}
	h, path := newLaunchHandler(t, host)

	rec := postJSON(t, h, "/api/tasks", `{"host":"","agent":"`+agentID+`","cwd":"`+cwd+`",`+
		`"prompt":"-h fix it","labels":[" api ","api","payment"]}`, nil)

	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"tmux_session":"task-0f0e0d0c","pending_labels":["api","payment"]}`, rec.Body.String())
	require.Equal(t, 1, host.launches())
	assert.Contains(t, host.scripts[0], "agent='"+agentID+"'")
	assert.NoFileExists(t, path, "nothing is recorded before the "+idNoun+" is known")
	assert.Equal(t, 1, h.pendingTaskLabels.Len())
}
