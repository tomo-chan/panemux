package api

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"panemux/internal/preview"
	"panemux/internal/requestsecurity"
	"panemux/internal/taskevents"
)

// BoardRoutePrefix is the path prefix of the Agent Board API.
const BoardRoutePrefix = "/api/board"

// Mount registers the whole /api surface on r.
//
// This function is the single definition of the route table. Production
// wiring in internal/server and this package's own handler tests both go
// through it, so a route cannot be renamed, moved, or added in one place and
// silently missed in the other. That used to be possible: the handler tests
// built their own chi router listing the routes by hand, and the two had
// already drifted — /api/board/* was registered there flat and with no
// middleware, a shape that never existed in production. See
// docs/engineering/quality-gates.md's gate G3, and issue #178.
//
// Authentication is not this table's concern: internal/server requires the
// token on every /api and /ws path except AuthExchangePath, before routing,
// so a route added here cannot be left unauthenticated. See
// docs/security/auth.md.
func (h *Handler) Mount(r chi.Router) {
	r.Route("/api", func(r chi.Router) {
		r.Use(requestsecurity.Middleware)
		r.Use(h.touchAfter)
		r.Get("/layout", h.GetLayout)
		r.Put("/layout", h.PutLayout)
		r.Get("/workspaces", h.GetWorkspaces)
		r.Post("/workspaces", h.PostWorkspace)
		r.Put("/workspaces/active", h.PutActiveWorkspace)
		r.Put("/workspaces/tab-position", h.PutWorkspaceTabPosition)
		r.Put("/workspaces/vertical-bar-width", h.PutWorkspaceVerticalBarWidth)
		r.Put("/workspaces/{id}", h.PutWorkspace)
		r.Delete("/workspaces/{id}", h.DeleteWorkspace)
		r.Put("/workspaces/{id}/layout", h.PutWorkspaceLayout)
		r.Get("/sessions", h.GetSessions)
		r.Post("/sessions", h.PostSession)
		r.Delete("/sessions/{id}", h.DeleteSession)
		r.Post("/sessions/{id}/restart", h.RestartSession)
		r.Post("/sessions/{id}/open-vscode", h.PostOpenVSCode)
		r.Post("/sessions/{id}/open-url", h.PostOpenURL)
		r.Post("/sessions/{id}/preview", h.PostSessionPreview)
		r.Get("/sessions/{id}/git-info", h.GetGitInfo)
		r.Get("/display", h.GetDisplay)
		r.Get("/ssh-connections", h.GetSSHConnections)
		r.Get("/config/ssh-connections", h.GetConfigSSHConnections)
		r.Post("/config/ssh-connections", h.PostConfigSSHConnection)
		r.Put("/config/ssh-connections/{name}", h.PutConfigSSHConnection)
		r.Delete("/config/ssh-connections/{name}", h.DeleteConfigSSHConnection)
		r.Get("/ssh-config/hosts", h.GetSSHConfigHosts)
		r.Post("/ssh-config/hosts", h.PostSSHConfigHost)
		r.Get("/detect-shell", h.GetDetectShell)
		r.Get("/directories", h.GetDirectories)
		r.Get("/tasks", h.GetTasks)
		r.Post("/tasks/hosts/{name}/reconnect", h.PostTaskHostReconnect)
		r.Post("/tasks", h.PostTask)
		r.Post("/tasks/resume", h.PostTaskResume)
		r.Post("/tasks/attach", h.PostTaskAttach)
		r.Delete("/tasks/attach/{id}", h.DeleteTaskAttach)
		r.Post("/hosts/session-name", h.PostHostSessionName)
		r.Post("/hosts/terminal", h.PostHostTerminal)
		r.Delete("/hosts/terminal/{id}", h.DeleteHostTerminal)
		r.Post("/tasks/summary", h.PostTaskSummary)
		r.Post("/tasks/input-given", h.PostTaskInputGiven)
		r.Get("/tasks/codex-hook", h.GetTaskCodexHook)
		h.mountAgmsgRoutes(r)
		r.Post("/tasks/codex-hook", h.PostTaskCodexHook)
		r.Post("/tasks/codex-hook/auto-update", h.PostTaskCodexHookAutoUpdate)
		r.Put("/tasks/records", h.PutTaskRecord)
		r.Get("/session", h.GetSession)
		r.Post("/auth/codes", h.PostAuthCode)
		r.Post("/auth/exchange", h.PostAuthExchange)
	})
	// Previews sit outside /api and its origin check on purpose: a preview
	// page runs in an opaque origin (see internal/preview), so every request
	// it makes is cross-site, including those for its own stylesheets.
	r.Get(preview.RoutePrefix+"/{token}/*", h.ServePreview)
	r.Route(BoardRoutePrefix, func(r chi.Router) {
		r.Use(requestsecurity.Middleware)
		r.Use(h.touchAfter)
		r.Get("/status", h.GetBoardStatus)
		r.Get("/messages", h.GetBoardMessages)
		r.Post("/broadcast", h.PostBoardBroadcast)
		r.Get("/command/history", h.GetBoardCommandHistory)
	})
}

func (h *Handler) mountAgmsgRoutes(r chi.Router) {
	r.Get("/hosts/agent", h.GetHostAgent)
	r.Post("/hosts/agent", h.PostHostAgent)
	r.Get("/hosts/agmsg", h.GetAgmsgTool)
	r.Post("/hosts/agmsg", h.PostAgmsgTool)
	r.Post("/hosts/agmsg/auto-update", h.PostAgmsgAutoUpdate)
}

// touchAfter tells event subscribers which topic a successful change made,
// so no screen polls for it. Every change goes through this table, so a new
// route cannot forget it. See docs/backend/tasks/events.md.
func (h *Handler) touchAfter(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		topic, ok := touchedTopic(r)
		if !ok {
			next.ServeHTTP(w, r)
			return
		}
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		next.ServeHTTP(ww, r)
		if ww.Status() < http.StatusBadRequest {
			h.touched(topic)
		}
	})
}

// Request paths touchedTopic names.
const (
	apiLayoutPath     = "/api/layout"
	apiTasksPath      = "/api/tasks"
	apiHostAgentPath  = "/api/hosts/agent"
	apiWorkspacesPath = "/api/workspaces"
)

// touchedTopic is the topic a request changes, if it changes one. A change
// to the task list makes every tab read /api/tasks, which collects from every
// host, so only the changes that list shows are named here; opening a
// terminal, a preview or a URL, or moving a tab bar, touches nothing.
func touchedTopic(r *http.Request) (taskevents.Topic, bool) {
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
		return "", false
	}
	p := r.URL.Path
	switch {
	case strings.HasPrefix(p, BoardRoutePrefix+"/"):
		return taskevents.TopicBoard, true
	case p == "/api/sessions" || p == apiLayoutPath || p == apiWorkspacesPath,
		r.Method == http.MethodDelete && (strings.HasPrefix(p, "/api/sessions/") || strings.HasPrefix(p, "/api/workspaces/")),
		strings.HasPrefix(p, "/api/sessions/") && strings.HasSuffix(p, "/restart"),
		strings.HasPrefix(p, "/api/workspaces/") && strings.HasSuffix(p, "/layout"):
		return taskevents.TopicSessions, true
	case p == apiTasksPath, p == "/api/tasks/resume", p == "/api/tasks/records", p == "/api/tasks/input-given",
		strings.HasPrefix(p, "/api/tasks/codex-hook"), strings.HasPrefix(p, "/api/tasks/hosts/"),
		strings.HasPrefix(p, "/api/hosts/agmsg"), p == apiHostAgentPath,
		strings.HasPrefix(p, "/api/config/ssh-connections"), p == "/api/ssh-config/hosts":
		return taskevents.TopicTasks, true
	default:
		return "", false
	}
}

// SetTouch registers how the handler tells event subscribers a topic changed.
func (h *Handler) SetTouch(touch func(taskevents.Topic)) {
	h.touch = touch
}

func (h *Handler) touched(topic taskevents.Topic) {
	if h.touch != nil {
		h.touch(topic)
	}
}
