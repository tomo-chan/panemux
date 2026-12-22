package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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

// changingRoutes is every route a GET does not reach, with the topic its
// success touches, or why it touches none. touchedTopic is an allow list: a
// route missing from it touches nothing, so a new route fails
// TestEveryChangingRouteIsClassified until it is placed here.
var changingRoutes = map[string]struct {
	topic  taskevents.Topic
	reason string
}{
	"POST /api/auth/codes":                      {reason: "signs a browser in; no task or session changes"},
	"POST /api/auth/exchange":                   {reason: "signs a browser in; no task or session changes"},
	"POST /api/config/ssh-connections":          {topic: taskevents.TopicTasks},
	"PUT /api/config/ssh-connections/{name}":    {topic: taskevents.TopicTasks},
	"DELETE /api/config/ssh-connections/{name}": {topic: taskevents.TopicTasks},
	"POST /api/ssh-config/hosts":                {topic: taskevents.TopicTasks},
	"POST /api/hosts/agent":                     {topic: taskevents.TopicTasks},
	"POST /api/hosts/agmsg":                     {topic: taskevents.TopicTasks},
	"POST /api/hosts/agmsg/auto-update":         {topic: taskevents.TopicTasks},
	"POST /api/hosts/session-name":              {reason: "only names a host terminal's session"},
	"POST /api/hosts/terminal":                  {reason: "opens a host terminal, which is no pane and no task"},
	"DELETE /api/hosts/terminal/{id}":           {reason: "closes a host terminal, which is no pane and no task"},
	"PUT /api/layout":                           {topic: taskevents.TopicSessions},
	"POST /api/sessions":                        {topic: taskevents.TopicSessions},
	"DELETE /api/sessions/{id}":                 {topic: taskevents.TopicSessions},
	"POST /api/sessions/{id}/restart":           {topic: taskevents.TopicSessions},
	"POST /api/sessions/{id}/open-url":          {reason: "opens a URL; the pane is unchanged"},
	"POST /api/sessions/{id}/open-vscode":       {reason: "opens an editor; the pane is unchanged"},
	"POST /api/sessions/{id}/preview":           {reason: "opens a preview; the pane is unchanged"},
	"POST /api/tasks":                           {topic: taskevents.TopicTasks},
	"POST /api/tasks/resume":                    {topic: taskevents.TopicTasks},
	"PUT /api/tasks/records":                    {topic: taskevents.TopicTasks},
	"POST /api/tasks/input-given":               {topic: taskevents.TopicTasks},
	"POST /api/tasks/codex-hook":                {topic: taskevents.TopicTasks},
	"POST /api/tasks/codex-hook/auto-update":    {topic: taskevents.TopicTasks},
	"POST /api/tasks/hosts/{name}/reconnect":    {topic: taskevents.TopicTasks},
	"POST /api/tasks/attach": {
		reason: "the pane it opens is a session watchSessionStates touches; a task touch would collect every host",
	},
	"DELETE /api/tasks/attach/{id}":          {reason: "the pane it closes is a session watchSessionStates touches"},
	"POST /api/tasks/summary":                {reason: "asking changes nothing yet; the finished summary touches tasks"},
	"POST /api/workspaces":                   {topic: taskevents.TopicSessions},
	"DELETE /api/workspaces/{id}":            {topic: taskevents.TopicSessions},
	"PUT /api/workspaces/{id}/layout":        {topic: taskevents.TopicSessions},
	"PUT /api/workspaces/{id}":               {reason: "renames a workspace; no session or task changes"},
	"PUT /api/workspaces/active":             {reason: "a display choice; no session or task changes"},
	"PUT /api/workspaces/tab-position":       {reason: "a display choice; no session or task changes"},
	"PUT /api/workspaces/vertical-bar-width": {reason: "a display choice; no session or task changes"},
}

// Every route that is not a GET is in changingRoutes, and touchedTopic
// answers for it what the table says.
func TestEveryChangingRouteIsClassified(t *testing.T) {
	h := newTestHandler(defaultTestConfig(), session.NewManager())
	t.Cleanup(h.Close)
	seen := map[string]bool{}
	require.NoError(t, chi.Walk(setupRouterWithHandler(h),
		func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
			if method == http.MethodGet || !strings.HasPrefix(route, "/api/") {
				return nil
			}
			key := method + " " + route
			seen[key] = true
			want, ok := changingRoutes[key]
			if !assert.True(t, ok, "%s is not in changingRoutes: name its topic, or why it touches none", key) {
				return nil
			}
			path := strings.NewReplacer("{id}", "x", "{name}", "x").Replace(route)
			topic, touches := touchedTopic(httptest.NewRequest(method, path, nil))
			assert.Equal(t, want.topic, topic, key)
			assert.Equal(t, want.topic != "", touches, key)
			assert.True(t, want.topic != "" || want.reason != "", "%s touches nothing without a reason", key)
			return nil
		}))
	for key := range changingRoutes {
		assert.True(t, seen[key], "%s is in changingRoutes but not mounted", key)
	}
}

// Only a change that succeeded is announced, through the real route table.
func TestTouchAfter_AnnouncesSuccessfulChangesOnly(t *testing.T) {
	h := newTestHandler(defaultTestConfig(), session.NewManager())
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
	h := newTestHandler(defaultTestConfig(), session.NewManager())
	var got []taskevents.Topic
	h.SetTouch(func(topic taskevents.Topic) { got = append(got, topic) })

	taskServiceOptions(h).ListChanged()

	assert.Equal(t, []taskevents.Topic{taskevents.TopicTasks}, got)
}

// The composition's invalidation callback is this one method: when the
// observer or the launcher reports a change, the tasks topic is what the
// stream's subscribers must hear.
func TestTouchTasks_PublishesTheTasksTopic(t *testing.T) {
	h := newTestHandler(defaultTestConfig(), session.NewManager())
	var got []taskevents.Topic
	h.SetTouch(func(topic taskevents.Topic) { got = append(got, topic) })

	h.TouchTasks()

	assert.Equal(t, []taskevents.Topic{taskevents.TopicTasks}, got)
}
