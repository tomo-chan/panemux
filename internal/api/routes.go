package api

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"panemux/internal/preview"
	"panemux/internal/requestsecurity"
)

// BoardRoutePrefix is the path prefix for the only part of the HTTP API that
// is gated behind the board bearer token. It is exported so the server that
// mounts these routes can name the same prefix its auth middleware guards
// instead of repeating the literal.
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
// boardAuth wraps the BoardRoutePrefix sub-router. Production passes the
// bearer-token middleware. A nil value mounts those routes without bearer-token
// middleware, which is what handler-level tests want: whether the token is
// actually enforced is internal/server's contract and is tested there,
// against the router this repository really serves.
func (h *Handler) Mount(r chi.Router, boardAuth func(http.Handler) http.Handler) {
	r.Route("/api", func(r chi.Router) {
		r.Use(requestsecurity.Middleware)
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
		// Deliberately NOT placed under /board/ — chi routes any path
		// starting with /api/board/ into the BoardRoutePrefix sub-router
		// below regardless of where else a handler for that path is
		// registered, so a route literally named /api/board/session-token
		// would always be caught by boardAuth even when defined here. See
		// GetBoardSessionToken's own doc comment for why this one route
		// must stay unauthenticated.
		r.Get("/session-token", h.GetBoardSessionToken)
	})
	// Previews sit outside /api and its origin check on purpose: a preview
	// page runs in an opaque origin (see internal/preview), so every request
	// it makes is cross-site, including those for its own stylesheets.
	r.Get(preview.RoutePrefix+"/{token}/*", h.ServePreview)
	r.Route(BoardRoutePrefix, func(r chi.Router) {
		r.Use(requestsecurity.Middleware)
		if boardAuth != nil {
			r.Use(boardAuth)
		}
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
