package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/api"
	"panemux/internal/config"
	"panemux/internal/homedir"
	"panemux/internal/session"
	"panemux/internal/tasks"
)

// These tests pin what each /api route answers, through the package's
// public API only: NewHandler, Mount and SetTaskService, with a task
// collector whose host answers a fixed collection. They are the
// characterization api/handler.go is rebuilt against
// (docs/decisions/ideal-architecture.md): a route's status code for a given
// request, and for the task routes the state a request leaves behind.
// Requests that would start a process or write the config file are sent
// only in forms the handler refuses before doing so; POST /api/workspaces,
// which takes no body and starts a shell, is not sent. GET /api/tasks and a
// reconnect do try to connect to the ssh_connections host, through a Dial
// stub that fails without reaching the network.

const (
	apiCharNow     = int64(1_790_000_000)
	apiCharSession = "01a0e2b9-d054-7cc2-9278-a5e25ebcc524"
	apiCharTurn    = "01a0ec57-1885-7d80-82a2-420432147b62"
)

var apiScriptSection = regexp.MustCompile(`echo '::section ([a-z/]+)'`)

// codexWaitingHost answers the collection script with codex session
// apiCharSession waiting on a permission request, and every other section
// empty; a script without sections (the availability probe) gets no answer.
func codexWaitingHost(_ context.Context, script string) ([]byte, error) {
	names := apiScriptSection.FindAllStringSubmatch(script, -1)
	if len(names) == 0 {
		return nil, context.Canceled
	}
	rows := map[string][]string{
		"ps": {"31 1 codex"},
		"codex/open": {strings.Join([]string{
			"31", "10:00", strconv.FormatInt(apiCharNow-30, 10) + " 100",
			"inProgress " + strconv.FormatInt(apiCharNow-120, 10),
			`{"timestamp":"2026-09-27T11:58:30.057Z","type":"event_msg",` +
				`"payload":{"type":"task_started","turn_id":"` + apiCharTurn + `"}}`,
			"", `"cwd":"/workspace/user/project"`, `"originator":"codex-tui"`,
			"/remote/home/demo/.codex/sessions/2026/09/27/rollout-2026-09-27T11-57-03-" + apiCharSession + ".jsonl",
		}, "\t")},
		"codex/permission": {apiCharSession + " " + apiCharTurn + " " + strconv.FormatInt(apiCharNow-40, 10)},
	}
	out := []string{"::panemux-tasks v2", "::now " + strconv.FormatInt(apiCharNow, 10)}
	for _, m := range names {
		out = append(out, "::section "+m[1])
		out = append(out, rows[m[1]]...)
	}
	return []byte(strings.Join(append(out, "::end"), "\n") + "\n"), nil
}

func newCharacterizedRouter(t *testing.T) *chi.Mux {
	t.Helper()
	homedir.SetForTest(t, t.TempDir())
	cfg := &config.Config{Data: config.Data{
		Server: config.ServerConfig{Port: 8080, Host: "127.0.0.1"},
		Workspaces: config.WorkspacesConfig{
			Active: "one",
			Items: []config.WorkspaceConfig{
				{ID: "one", Title: "One", Layout: config.LayoutNode{
					Direction: "horizontal",
					Children:  []config.LayoutChild{{Size: 100, Pane: &config.PaneConfig{ID: "main", Type: "local"}}},
				}},
				{ID: "two", Title: "Two", Layout: config.LayoutNode{
					Direction: "horizontal",
					Children:  []config.LayoutChild{{Size: 100, Pane: &config.PaneConfig{ID: "side", Type: "local"}}},
				}},
			},
		},
		SSHConnections: map[string]config.SSHConnection{
			"build-box": {Host: "build.example.test", User: "demo", Port: 22},
		},
	}}
	h := api.NewHandler(cfg, session.NewManager())
	h.SetTaskService(tasks.New(tasks.Options{
		Hosts:    func() []string { return []string{"build-box"} },
		Dial:     func(string) (tasks.Conn, error) { return nil, errors.New("no network in this test") },
		RunLocal: codexWaitingHost,
		Logf:     func(string, ...any) {},
	}))
	t.Cleanup(h.Close)
	r := chi.NewRouter()
	h.Mount(r)
	return r
}

func serve(t *testing.T, r http.Handler, method, path, body string, header ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

var routeCases = []struct {
	method string
	path   string
	body   string
	want   int
}{
	{http.MethodGet, "/api/layout", "", http.StatusOK},
	{http.MethodPut, "/api/layout", "{", http.StatusBadRequest},
	{http.MethodGet, "/api/workspaces", "", http.StatusOK},
	{http.MethodPut, "/api/workspaces/active", `{"id":"nope"}`, http.StatusNotFound},
	{http.MethodPut, "/api/workspaces/tab-position", `{"position":"diagonal"}`, http.StatusUnprocessableEntity},
	{http.MethodPut, "/api/workspaces/vertical-bar-width", `{"width":1}`, http.StatusUnprocessableEntity},
	{http.MethodPut, "/api/workspaces/nope", `{"title":"x"}`, http.StatusNotFound},
	{http.MethodDelete, "/api/workspaces/nope", "", http.StatusNotFound},
	{http.MethodPut, "/api/workspaces/nope/layout", `{"direction":"horizontal","children":[]}`, http.StatusNotFound},
	{http.MethodGet, "/api/sessions", "", http.StatusOK},
	{http.MethodPost, "/api/sessions", "{", http.StatusBadRequest},
	{http.MethodDelete, "/api/sessions/nope", "", http.StatusNotFound},
	{http.MethodPost, "/api/sessions/nope/restart", "", http.StatusNotFound},
	{http.MethodPost, "/api/sessions/nope/open-vscode", "", http.StatusNotFound},
	{http.MethodPost, "/api/sessions/nope/open-url", `{"url":"http://127.0.0.1:3000/"}`, http.StatusNotFound},
	{http.MethodPost, "/api/sessions/nope/preview", `{"path":"README.md"}`, http.StatusNotFound},
	{http.MethodGet, "/api/sessions/nope/git-info", "", http.StatusNotFound},
	{http.MethodGet, "/api/display", "", http.StatusOK},
	{http.MethodGet, "/api/ssh-connections", "", http.StatusOK},
	{http.MethodGet, "/api/config/ssh-connections", "", http.StatusOK},
	{http.MethodPost, "/api/config/ssh-connections", "{", http.StatusBadRequest},
	{http.MethodPut, "/api/config/ssh-connections/nope", `{"host":"h","user":"u","port":22}`, http.StatusNotFound},
	{http.MethodDelete, "/api/config/ssh-connections/nope", "", http.StatusNotFound},
	{http.MethodGet, "/api/ssh-config/hosts", "", http.StatusOK},
	{http.MethodPost, "/api/ssh-config/hosts", "{", http.StatusBadRequest},
	{http.MethodGet, "/api/detect-shell?connection=nope", "", http.StatusNotFound},
	{http.MethodGet, "/api/directories?connection=nope", "", http.StatusNotFound},
	{http.MethodGet, "/api/tasks", "", http.StatusOK},
	{http.MethodPost, "/api/tasks/hosts/nope/reconnect", "", http.StatusNotFound},
	{http.MethodPost, "/api/tasks/hosts/build-box/reconnect", "", http.StatusNoContent},
	{http.MethodPost, "/api/tasks", "{", http.StatusBadRequest},
	{http.MethodPost, "/api/tasks/resume", "{", http.StatusBadRequest},
	{http.MethodPost, "/api/tasks/attach", "{", http.StatusBadRequest},
	{http.MethodDelete, "/api/tasks/attach/nope", "", http.StatusNotFound},
	{http.MethodPost, "/api/hosts/session-name", "{", http.StatusBadRequest},
	{http.MethodPost, "/api/hosts/terminal", "{", http.StatusBadRequest},
	{http.MethodDelete, "/api/hosts/terminal/nope", "", http.StatusNotFound},
	{http.MethodPost, "/api/tasks/summary", `{"host":"","session_id":"x"}`, http.StatusConflict},
	{http.MethodPost, "/api/tasks/input-given", `{"wait_signature":""}`, http.StatusBadRequest},
	{http.MethodPost, "/api/tasks/input-given", `{"wait_signature":"w","extra":1}`, http.StatusBadRequest},
	{http.MethodPost, "/api/tasks/input-given", `{"host":"nope","wait_signature":"w"}`, http.StatusNotFound},
	{http.MethodPost, "/api/tasks/input-given", `{"wait_signature":"w"}`, http.StatusNoContent},
	{http.MethodGet, "/api/tasks/codex-hook?host=nope", "", http.StatusNotFound},
	{http.MethodPost, "/api/tasks/codex-hook", "{", http.StatusBadRequest},
	{http.MethodPost, "/api/tasks/codex-hook/auto-update", "{", http.StatusBadRequest},
	{http.MethodGet, "/api/hosts/agent?host=nope", "", http.StatusNotFound},
	{http.MethodPost, "/api/hosts/agent", "{", http.StatusBadRequest},
	{http.MethodGet, "/api/hosts/agmsg?host=nope", "", http.StatusNotFound},
	// The agmsg routes answer 404 while agent_board is not enabled.
	{http.MethodPost, "/api/hosts/agmsg", "{", http.StatusNotFound},
	{http.MethodPost, "/api/hosts/agmsg/auto-update", "{", http.StatusNotFound},
	{http.MethodPut, "/api/tasks/records", "{", http.StatusBadRequest},
	{http.MethodGet, "/api/session", "", http.StatusOK},
	{http.MethodPost, "/api/auth/codes", "", http.StatusOK},
	{http.MethodPost, "/api/auth/exchange", "{", http.StatusBadRequest},
	{http.MethodGet, "/preview/nope/index.html", "", http.StatusNotFound},
}

func TestCharacterization_RouteStatuses(t *testing.T) {
	r := newCharacterizedRouter(t)
	for _, tt := range routeCases {
		t.Run(tt.method+" "+tt.path+" "+tt.body, func(t *testing.T) {
			// The status must come from a route's handler, not from the
			// router finding none: a 404 alone would pass with the route gone.
			path, _, _ := strings.Cut(tt.path, "?")
			require.True(t, r.Match(chi.NewRouteContext(), tt.method, path), "no route matches")
			w := serve(t, r, tt.method, tt.path, tt.body)
			assert.Equal(t, tt.want, w.Code, w.Body.String())
		})
	}
}

// Every route Mount registers has a row in routeCases, so a route added
// without one, or a row whose route is gone, fails here.
func TestCharacterization_RouteTableCoversEveryRoute(t *testing.T) {
	r := newCharacterizedRouter(t)
	covered := map[string]bool{}
	require.NoError(t, chi.Walk(r, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if reason, ok := routesNotSent[method+" "+route]; ok {
			covered[method+" "+route] = true
			t.Logf("%s %s is not sent: %s", method, route, reason)
			return nil
		}
		pattern := routePattern(route)
		for _, tt := range routeCases {
			path, _, _ := strings.Cut(tt.path, "?")
			if tt.method == method && pattern.MatchString(path) {
				covered[method+" "+route] = true
				return nil
			}
		}
		t.Errorf("no row in routeCases for %s %s", method, route)
		return nil
	}))
	assert.NotEmpty(t, covered)
}

// routesNotSent are the routes the table leaves out, and why.
var routesNotSent = map[string]string{
	"POST /api/workspaces": "it takes no body and starts a shell for the new workspace's pane",
}

// routePattern is a chi route pattern as a regular expression: a {param}
// matches one path segment and a trailing * the rest.
func routePattern(route string) *regexp.Regexp {
	var b strings.Builder
	b.WriteString("^")
	last := 0
	for _, m := range routeWildcard.FindAllStringIndex(route, -1) {
		b.WriteString(regexp.QuoteMeta(route[last:m[0]]))
		if route[m[0]] == '*' {
			b.WriteString(".*")
		} else {
			b.WriteString("[^/]+")
		}
		last = m[1]
	}
	b.WriteString(regexp.QuoteMeta(route[last:]) + "$")
	return regexp.MustCompile(b.String())
}

var routeWildcard = regexp.MustCompile(`\{[^}]+\}|\*`)

// A browser request from another site is refused on every /api route
// before the handler runs.
func TestCharacterization_CrossSiteRequestsAreRefused(t *testing.T) {
	r := newCharacterizedRouter(t)
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/api/tasks"},
		{http.MethodPost, "/api/tasks/input-given"},
		{http.MethodPut, "/api/tasks/records"},
		{http.MethodGet, "/api/layout"},
		{http.MethodPost, "/api/sessions"},
	} {
		w := serve(t, r, route.method, route.path, "{}", "Origin", "https://attacker.example", "Sec-Fetch-Site", "cross-site")
		assert.Equal(t, http.StatusForbidden, w.Code, route.method+" "+route.path)
	}
}

type characterizedTask struct {
	ID            string   `json:"id"`
	State         string   `json:"state"`
	WaitingFor    string   `json:"waiting_for"`
	WaitSignature string   `json:"wait_signature"`
	Labels        []string `json:"labels"`
	Done          bool     `json:"done"`
}

func getTasks(t *testing.T, r http.Handler) (hosts []map[string]any, list []characterizedTask) {
	t.Helper()
	w := serve(t, r, http.MethodGet, "/api/tasks", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var resp struct {
		Hosts []map[string]any    `json:"hosts"`
		Tasks []characterizedTask `json:"tasks"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	return resp.Hosts, resp.Tasks
}

// GET /api/tasks lists the host's waiting codex task; "Input given" with its
// wait signature shows it busy on the next GET.
func TestCharacterization_InputGivenOverHTTP(t *testing.T) {
	r := newCharacterizedRouter(t)
	_, list := getTasks(t, r)
	require.Len(t, list, 1)
	waiting := list[0]
	assert.Equal(t, "local:codex:"+apiCharSession, waiting.ID)
	assert.Equal(t, "wait", waiting.State)
	assert.Equal(t, "a permission request from codex", waiting.WaitingFor)
	require.NotEmpty(t, waiting.WaitSignature)

	body, err := json.Marshal(map[string]string{"wait_signature": waiting.WaitSignature})
	require.NoError(t, err)
	require.Equal(t, http.StatusNoContent, serve(t, r, http.MethodPost, "/api/tasks/input-given", string(body)).Code)

	_, list = getTasks(t, r)
	require.Len(t, list, 1)
	assert.Equal(t, "busy", list[0].State)
	assert.Empty(t, list[0].WaitSignature)
}

// PUT /api/tasks/records keeps a task's labels and done mark, and GET
// /api/tasks carries them on the task.
func TestCharacterization_TaskRecordsOverHTTP(t *testing.T) {
	r := newCharacterizedRouter(t)
	put := `{"host":"","agent":"codex","session_id":"` + apiCharSession + `","labels":["review"],"done":true}`
	w := serve(t, r, http.MethodPut, "/api/tasks/records", put)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	_, list := getTasks(t, r)
	require.Len(t, list, 1)
	assert.Equal(t, []string{"review"}, list[0].Labels)
	assert.True(t, list[0].Done)
}
