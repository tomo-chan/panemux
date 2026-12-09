// Package server wires together the chi router, API handlers, and embedded frontend.
package server

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"panemux/internal/api"
	"panemux/internal/board"
	"panemux/internal/commandcenter"
	"panemux/internal/config"
	"panemux/internal/portforward"
	"panemux/internal/preview"
	"panemux/internal/requestsecurity"
	"panemux/internal/session"
	"panemux/internal/taskevents"
	"panemux/internal/ws"
)

// Server is the HTTP server.
type Server struct {
	cfg      *config.Config
	manager  *session.Manager
	httpSrv  *http.Server
	forwards *portforward.Registry
	// taskEvents publishes the task event stream, /ws/tasks/events.
	taskEvents *taskevents.Publisher
	// watchCtx scopes watchSessionStates, which Start begins; stopWatch
	// ends it. Both are set in New, before any goroutine reads them.
	watchCtx  context.Context
	stopWatch context.CancelFunc
	api       *api.Handler
}

// taskEventOptions configures the task event publisher New builds. The
// contract fixture shortens its cycle; nothing else changes it.
var taskEventOptions = taskevents.Options{}

// New creates a new server instance. commandRunner may be nil when
// command_center.enabled is false — the /ws/board/command route is simply
// not registered in that case, so it 404s like any other undefined route
// rather than panicking on a nil runner.
func New(
	cfg *config.Config, manager *session.Manager, boardCache *board.BoardCache, boardRelay *board.Relay,
	commandRunner *commandcenter.Runner, frontendFS fs.FS, handlers ...*api.Handler,
) *Server {
	r := chi.NewRouter()
	// server.host may be "[::1]": the listen address is built by plain concatenation below.
	if requestsecurity.LoopbackHost(net.JoinHostPort(strings.Trim(cfg.Server.Host, "[]"), "80")) {
		r.Use(loopbackHostMiddleware)
	}
	r.Use(middleware.Logger)
	r.Use(middleware.Recoverer)
	r.Use(corsMiddleware)
	r.Use(authMiddleware(cfg.Server.AuthToken))
	r.Use(securityHeadersMiddleware)

	var apiHandler *api.Handler
	if len(handlers) > 0 {
		apiHandler = handlers[0]
	} else {
		apiHandler = api.NewHandler(cfg, manager, boardCache, boardRelay)
	}
	apiHandler.SetCommandCenterAvailable(commandRunner != nil)
	// A separate classic bundle runs only in an opaque preview origin.
	// Empty frontendFS is used by API-only test servers; their Markdown stays
	// readable without a runtime, with its original script-free policy.
	if script, err := fs.ReadFile(frontendFS, "frontend/dist/preview-assets/mermaid.js"); err == nil {
		runtime := preview.NewMermaidRuntime(script)
		apiHandler.SetPreviewRuntime(runtime)
		r.Get("/preview-assets/*", runtime.ServeHTTP)
	} else {
		r.Get("/preview-assets/*", http.NotFound)
	}
	// Loopback forwards are process-wide state (they bind ports on this
	// host), so the server owns the registry and closes it on shutdown.
	forwards := portforward.New(portforward.Options{})
	apiHandler.SetPortForwards(forwards)
	wsHandler := ws.NewHandler(manager)
	// One publisher serves REST readers, event subscribers, and enabled
	// Board; the server starts Board demand and joins workers on shutdown.
	taskEvents := taskevents.New(apiHandler.TaskEventSource(), taskEventOptions)
	apiHandler.SetTaskObservation(taskEvents.Collect)
	// Changes outside task observation reach every tab as touch frames, so
	// no screen polls for them. See docs/backend/tasks/events.md.
	apiHandler.SetTouch(taskEvents.Touch)
	if boardCache != nil {
		boardCache.OnChange(func() { taskEvents.Touch(taskevents.TopicBoard) })
	}
	taskEventsHandler := ws.NewTaskEventsHandler(taskEvents)
	registerRoutes(r, apiHandler, wsHandler, taskEventsHandler, commandRunner, frontendFS, cfg.Server.AuthToken)

	watchCtx, stopWatch := context.WithCancel(context.Background())
	addr := fmt.Sprintf("%s:%d", cfg.Server.Host, cfg.Server.Port)
	return &Server{
		cfg:        cfg,
		manager:    manager,
		forwards:   forwards,
		taskEvents: taskEvents,
		api:        apiHandler,
		watchCtx:   watchCtx,
		stopWatch:  stopWatch,
		httpSrv: &http.Server{
			Addr:           addr,
			Handler:        r,
			ReadTimeout:    30 * time.Second,
			WriteTimeout:   0, // no timeout for WebSocket connections
			IdleTimeout:    120 * time.Second,
			MaxHeaderBytes: 1 << 20,
		},
	}
}

func registerRoutes(
	r chi.Router, apiHandler *api.Handler, wsHandler *ws.Handler, taskEventsHandler *ws.TaskEventsHandler,
	commandRunner *commandcenter.Runner, frontendFS fs.FS, authToken string,
) {
	// The route table lives in internal/api (api.Handler.Mount); New's
	// authMiddleware already requires the token on every /api and /ws path.
	apiHandler.Mount(r)
	r.Get("/ws/{sessionID}", wsHandler.ServeHTTP)
	// The task event stream's two segments cannot be taken by a pane id,
	// which /ws/{sessionID} matches as one segment. See docs/api/tasks.md.
	r.Get("/ws/tasks/events", taskEventsHandler.ServeHTTP)
	// /ws/board/command is only registered when the command center is
	// enabled (commandRunner != nil) — see docs/backend/agent-board/command-center.md.
	if commandRunner != nil {
		boardCommandHandler := ws.NewBoardCommandHandler(commandRunner, authToken)
		r.Get("/ws/board/command", boardCommandHandler.ServeHTTP)
	}
	registerFrontend(r, frontendFS)
}

func registerFrontend(r chi.Router, frontendFS fs.FS) {
	distFS, err := fs.Sub(frontendFS, "frontend/dist")
	if err != nil {
		r.Get("/*", http.FileServer(http.Dir("frontend/dist")).ServeHTTP)
		return
	}
	fileServer := http.FileServer(http.FS(distFS))
	r.Get("/*", func(w http.ResponseWriter, req *http.Request) {
		// SPA fallback: serve index.html for non-asset routes
		if _, err := distFS.Open(req.URL.Path[1:]); err != nil {
			req.URL.Path = "/"
		}
		fileServer.ServeHTTP(w, req)
	})
}

// IssueLoginCode returns a one-time code that signs a browser in.
func (s *Server) IssueLoginCode() (string, error) {
	code, err := s.api.IssueLoginCode()
	if err != nil { //coverage:exempt issuing fails only when crypto/rand does
		return "", fmt.Errorf("issuing login code: %w", err)
	}
	return code, nil
}

// touchSessions tells event subscribers the panes' sessions changed.
func (s *Server) touchSessions() {
	s.taskEvents.Touch(taskevents.TopicSessions)
}

// Addr returns the server address.
func (s *Server) Addr() string {
	return s.httpSrv.Addr
}

// Start begins listening and serving.
func (s *Server) Start() error {
	go watchSessionStates(s.watchCtx, s.manager, sessionWatchInterval, s.touchSessions)
	if s.cfg.AgentBoard.Enabled {
		s.taskEvents.Observe()
	}
	if err := s.httpSrv.ListenAndServe(); err != nil {
		if errors.Is(err, http.ErrServerClosed) {
			return http.ErrServerClosed
		}
		return fmt.Errorf("starting HTTP server: %w", err)
	}
	return nil
}

// Shutdown gracefully stops the server and closes every loopback port
// forward it opened on this host and every connection the task dashboard
// holds open.
func (s *Server) Shutdown(ctx context.Context) error {
	s.stopWatch()
	s.forwards.Close()
	s.taskEvents.Close()
	s.taskEvents.Wait()
	s.api.Close()
	if err := s.httpSrv.Shutdown(ctx); err != nil {
		return fmt.Errorf("shutting down HTTP server: %w", err)
	}
	return nil
}

func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Guard the entire protected path before CORS/preflight or route dispatch,
		// including unsupported methods and routes not yet registered.
		if apiOrWSPath(r.URL.Path) && requestsecurity.Refuse(w, r) {
			return
		}
		origin := r.Header.Get("Origin")
		if origin != "" && requestsecurity.Allowed(r) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func securityHeadersMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		next.ServeHTTP(w, r)
	})
}

func loopbackHostMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !requestsecurity.LoopbackHost(r.Host) {
			http.Error(w, "loopback Host required", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
