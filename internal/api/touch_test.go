package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"panemux/internal/session"
	"panemux/internal/taskevents"
)

func TestTouchedTopic(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		topic        taskevents.Topic
		ok           bool
	}{
		{http.MethodGet, "/api/tasks", "", false},
		{http.MethodHead, "/api/tasks", "", false},
		{http.MethodOptions, "/api/tasks", "", false},
		{http.MethodPost, "/api/auth/codes", "", false},
		{http.MethodPost, "/api/board/broadcast", taskevents.TopicBoard, true},
		{http.MethodPost, "/api/sessions", taskevents.TopicSessions, true},
		{http.MethodDelete, "/api/sessions/p1", taskevents.TopicSessions, true},
		{http.MethodPost, "/api/sessions/p1/restart", taskevents.TopicSessions, true},
		{http.MethodPost, "/api/workspaces", taskevents.TopicSessions, true},
		{http.MethodDelete, "/api/workspaces/w1", taskevents.TopicSessions, true},
		{http.MethodPut, "/api/workspaces/w1/layout", taskevents.TopicSessions, true},
		{http.MethodPut, "/api/layout", taskevents.TopicSessions, true},
		{http.MethodPut, "/api/tasks/records", taskevents.TopicTasks, true},
		{http.MethodPost, "/api/tasks", taskevents.TopicTasks, true},
		{http.MethodPost, "/api/tasks/resume", taskevents.TopicTasks, true},
		{http.MethodPost, "/api/tasks/input-given", taskevents.TopicTasks, true},
		{http.MethodPost, "/api/tasks/codex-hook/auto-update", taskevents.TopicTasks, true},
		{http.MethodPost, "/api/tasks/hosts/box/reconnect", taskevents.TopicTasks, true},
		{http.MethodPost, "/api/hosts/agmsg", taskevents.TopicTasks, true},
		{http.MethodPost, "/api/hosts/agent", taskevents.TopicTasks, true},
		{http.MethodPost, "/api/config/ssh-connections", taskevents.TopicTasks, true},
		{http.MethodDelete, "/api/config/ssh-connections/box", taskevents.TopicTasks, true},
		{http.MethodPost, "/api/ssh-config/hosts", taskevents.TopicTasks, true},
		{http.MethodPut, "/api/workspaces/active", "", false},
		{http.MethodPut, "/api/workspaces/tab-position", "", false},
		{http.MethodPut, "/api/workspaces/w1", "", false},
		{http.MethodPost, "/api/sessions/p1/open-url", "", false},
		{http.MethodPost, "/api/sessions/p1/preview", "", false},
		{http.MethodPost, "/api/tasks/attach", "", false},
		{http.MethodDelete, "/api/tasks/attach/a1", "", false},
		{http.MethodPost, "/api/tasks/summary", "", false},
		{http.MethodPost, "/api/hosts/terminal", "", false},
		{http.MethodPost, "/api/hosts/session-name", "", false},
	} {
		topic, ok := touchedTopic(httptest.NewRequest(tc.method, tc.path, nil))
		assert.Equal(t, tc.ok, ok, tc.method+" "+tc.path)
		assert.Equal(t, tc.topic, topic, tc.method+" "+tc.path)
	}
}

// Only a change that succeeded is announced, through the real route table.
func TestTouchAfter_AnnouncesSuccessfulChangesOnly(t *testing.T) {
	h := NewHandler(defaultTestConfig(), session.NewManager(), nil, nil)
	var got []taskevents.Topic
	h.SetTouch(func(topic taskevents.Topic) { got = append(got, topic) })
	r := setupRouterWithHandler(h)

	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/layout", nil))
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPut, "/api/workspaces/active", nil))
	assert.Empty(t, got, "a read and a rejected body change nothing")

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/auth/codes", nil))
	assert.Equal(t, http.StatusOK, rec.Code)
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodDelete, "/api/sessions/nope", nil))
	assert.Empty(t, got)

	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/layout", strings.NewReader(`not json`)))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Empty(t, got, "a request refused with 400 changed nothing")

	rec = httptest.NewRecorder()
	body := strings.NewReader(`{"layout":{"direction":"horizontal","children":[]}}`)
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/layout", body))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, []taskevents.Topic{taskevents.TopicSessions}, got)
}

func TestTaskServiceOptions_FinishedSummaryTouchesTasks(t *testing.T) {
	h := NewHandler(defaultTestConfig(), session.NewManager(), nil, nil)
	var got []taskevents.Topic
	h.SetTouch(func(topic taskevents.Topic) { got = append(got, topic) })

	taskServiceOptions(h).ListChanged()

	assert.Equal(t, []taskevents.Topic{taskevents.TopicTasks}, got)
}
