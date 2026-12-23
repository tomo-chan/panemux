package api

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A new agy task has no conversation ID when it starts — agy picks one once
// it has its first instruction — so its labels are held and the response
// names only the tmux session the task will be found in.
func TestPostTask_AgyTaskHoldsItsLabelsUntilItsConversationIsKnown(t *testing.T) {
	host := &launchHost{answer: "::panemux-launch ok\n"}
	h, path := newLaunchHandler(t, host)

	rec := postJSON(t, h, "/api/tasks", `{"host":"","agent":"agy","cwd":"/workspace/user/project",`+
		`"prompt":"-h fix it","labels":[" api ","api","payment"]}`, nil)

	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"tmux_session":"task-0f0e0d0c","pending_labels":["api","payment"]}`, rec.Body.String())
	require.Equal(t, 1, host.launches())
	assert.Contains(t, host.scripts[0], "agent='agy'")
	assert.NoFileExists(t, path, "nothing is recorded before the conversation ID is known")
	assert.Equal(t, 1, h.pendingTaskLabels.Len())
}

func TestPostTask_AgyCLIMissingIsAConflict(t *testing.T) {
	host := &launchHost{answer: "::panemux-launch error no-agy\n"}
	h, _ := newLaunchHandler(t, host)

	rec := postJSON(t, h, "/api/tasks", `{"host":"","agent":"agy","cwd":"/w","prompt":"go","labels":["a"]}`, nil)

	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Contains(t, rec.Body.String(), "agy was not found on the host")
	assert.Equal(t, 0, h.pendingTaskLabels.Len())
}

func TestPostTaskResume_AgyRejectsANonUUIDBeforeLooking(t *testing.T) {
	host := &launchHost{answer: "::panemux-launch ok\n"}
	h, _ := newLaunchHandler(t, host)

	rec := postJSON(t, h, "/api/tasks/resume", `{"host":"","agent":"agy","session_id":"--help"}`, nil)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, 0, host.launches())
}
