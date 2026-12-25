// Package api provides HTTP REST API handlers for panemux.
package api

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"panemux/internal/agmsg"
	"panemux/internal/app"
	"panemux/internal/codexhook"
	"panemux/internal/config"
	"panemux/internal/domain/events"
	"panemux/internal/hostagent"
	"panemux/internal/hostexec"
	"panemux/internal/hosttools"
	"panemux/internal/portforward"
	"panemux/internal/ports"
	"panemux/internal/preview"
	"panemux/internal/session"
	"panemux/internal/sshconfig"
)

// Handler provides REST API endpoints.
//
//nolint:govet // keeps test injection hooks and binary-path overrides on one handler value
type Handler struct {
	readDirFn          func(name string) ([]os.DirEntry, error)
	manager            *session.Manager
	login              *loginCodes
	touch              func(events.Topic)
	hostGenerations    map[string]uint64
	hostGenerationsMu  sync.Mutex
	hostGeneration     uint64
	gitInfoCache       *swrCache[string, gitInfoResponse]
	tasks              *TaskApplication
	taskSnapshot       func(context.Context) app.Snapshot
	hostObserved       func(app.HostResult)
	execution          *hostexec.Pool
	hostTools          *hosttools.Service
	hostAgent          *hostagent.Client
	availabilityEvents func(string, func() []app.Availability)
	hostToolEvents     atomic.Value
	taskRecords        ports.TaskRecordStore
	// pendingTaskLabels holds the labels of tasks whose agents choose their
	// session IDs after launch (issue #264).
	pendingTaskLabels       *app.PendingLabels
	taskGitLookup           func(ctx context.Context, host, cwd string, withPR bool) *taskGitInfo
	taskGitCache            *swrCache[string, taskGitCacheEntry]
	taskGitSem              chan struct{}
	taskGitSemOnce          sync.Once
	createSession           func(*config.PaneConfig, map[string]config.SSHConnection) (session.Session, error)
	createTmuxAttach        TmuxAttachFactory
	boardAttaches           *boardAttaches
	detectLocalShellFn      func() (string, error)
	detectRemoteShellFn     func(cfg session.SSHConfig) (string, error)
	listRemoteDirectoriesFn func(cfg session.SSHConfig, path string, showHidden bool) (directoryBrowserResponse, error)
	listLocalDirectoriesFn  func(path string, showHidden bool) (directoryBrowserResponse, error)
	preferredCWDBySession   map[string][]preferredCWDState
	nowFn                   func() time.Time
	cfg                     *config.Config
	forwards                *portforward.Registry
	// previews holds the files opened in the split preview. It lives as
	// long as the server: a preview's tab outlives its pane.
	previews *preview.Registry
	// previewRelays and previewHosts relay the loopback URLs of SSH hosts
	// and hold the connections previews of those hosts use; both live as
	// long as the server, for the same reason.
	previewRelays   *preview.Relays
	previewHosts    *previewHosts
	restartInFlight map[string]struct{}
	ghBinaryPath    string
	codeBinaryPath  string
	sshConfigPath   string
	restartMu       sync.Mutex
	preferredCWDMu  sync.Mutex
	// cfgMu guards the parts of cfg the routes change — the workspaces and
	// layout, and ssh_connections — and every write of config.yaml, which
	// serializes all of cfg. A route that changes cfg or saves it holds it
	// for writing from its snapshot to its save, so one route's rollback can
	// never be persisted by another's save; readers hold it for reading. It
	// is not reentrant: code under it reads h.cfg.SSHConnections directly
	// rather than through sshConnections().
	cfgMu sync.RWMutex
}

const responseErrorKey = "error"

// NewHandler creates a new API handler.
func NewHandler(
	cfg *config.Config, manager *session.Manager,
) *Handler {
	h := &Handler{
		cfg:                   cfg,
		manager:               manager,
		sshConfigPath:         sshconfig.DefaultPath(),
		preferredCWDBySession: make(map[string][]preferredCWDState),
		restartInFlight:       make(map[string]struct{}),
		nowFn:                 time.Now,
		previews:              preview.NewRegistry(),
		previewRelays:         preview.NewRelays(),
		previewHosts:          newPreviewHosts(),
	}
	now := func() time.Time { return h.nowFn() }
	h.gitInfoCache = newSWRCache[string, gitInfoResponse](gitInfoCacheTTL, now)
	// A pane's Git context computed in the background reaches the sessions
	// overview through a touch, since no reader waits for it.
	h.gitInfoCache.onChange = func(string, bool) { h.touched(events.TopicSessions) }
	h.taskGitCache = newSWRCache[string, taskGitCacheEntry](gitInfoCacheTTL, now)
	// A task's Git context is served stale while it refreshes (a PR just
	// opened, a branch switched); the refreshed answer reaches the task list
	// through a touch. A first load is not announced: /api/tasks waits for it.
	h.taskGitCache.onChange = func(_ string, replaced bool) {
		if replaced {
			h.touched(events.TopicTasks)
		}
	}
	h.taskGitSemaphore()
	h.execution = hostexec.New(hostexec.Options{Hosts: h.taskHostNames, Dial: h.dialTaskHost})
	agentTool := hostagent.NewTool(h.execution, hostagent.Source{})
	h.hostAgent = hostagent.NewClient(agentTool, h.dialHostAgent)
	h.hostTools = hosttools.New(hosttools.Options{
		Hosts: h.taskHostNames,
		Tools: map[hosttools.ID]hosttools.Tool{
			hosttools.AgentTool:     agentTool,
			hosttools.AgmsgTool:     agmsg.NewTool(agmsg.ToolOptions{Execution: h.execution, Input: h.execution}),
			hosttools.CodexHookTool: codexhook.New(codexhook.Options{Execution: h.execution}),
		},
		CodexHookAuto: hosttools.NewCodexHookAutoStore(""),
		GlobalAuto:    map[hosttools.ID]func() bool{hosttools.AgmsgTool: h.agmsgAutoEnabled},
		Changed:       h.PublishHostTool,
	})
	h.login = newLoginCodes(func() time.Time { return h.nowFn() })
	h.pendingTaskLabels = app.NewPendingLabels(func() time.Time { return h.nowFn() }, log.Printf)
	h.createSession = session.CreateFromConfig
	h.createTmuxAttach = session.CreateTmuxAttach
	h.boardAttaches = newBoardAttaches()
	h.detectLocalShellFn = session.DetectLocalShell
	h.detectRemoteShellFn = session.DetectRemoteShell
	h.readDirFn = os.ReadDir
	h.listLocalDirectoriesFn = h.listLocalDirectories
	h.listRemoteDirectoriesFn = listRemoteDirectories
	return h
}

// ReadBoardConfig lets composition derive board routing under the config lock.
// The visitor must not retain pointers or call another Handler method.
func (h *Handler) ReadBoardConfig(visit func(*config.Config)) {
	h.cfgMu.RLock()
	defer h.cfgMu.RUnlock()
	visit(h.cfg)
}

// SetAvailabilityPublisher connects the availability half of /ws/events.
func (h *Handler) SetAvailabilityPublisher(publish func(string, func() []app.Availability)) {
	h.availabilityEvents = publish
}

// PublishAvailability hands the host's recomputation to the stream, which
// runs it under the publisher's serialization: the answer is read at the same
// point the event model is updated, so a paused invalidation's recompute can
// never overwrite a newer one. The recompute is the same computation GET
// /api/tasks serves, so the stream cannot drift from it.
func (h *Handler) PublishAvailability(name string) {
	if h.tasks == nil || h.availabilityEvents == nil {
		return
	}
	h.availabilityEvents(name, func() []app.Availability { return h.tasks.Availability(name) })
}

// SetHostToolPublisher connects the host-tool half of /ws/events.
func (h *Handler) SetHostToolPublisher(publish func(func() *events.HostToolView)) {
	h.hostToolEvents.Store(publish)
	if h.hostTools == nil {
		return
	}
	for _, change := range h.hostTools.KnownTools() {
		h.PublishHostTool(change)
	}
}

func (h *Handler) hostToolPublish() func(func() *events.HostToolView) {
	connected := h.hostToolEvents.Load()
	if connected == nil {
		return nil
	}
	return connected.(func(func() *events.HostToolView))
}

// PublishHostTool hands a host tool's recomputation to the stream. The
// recompute reads only the service's materialized cache and installer
// revision, never configuration; like availability, the publisher runs it at
// the same serialized point where the event model changes, so a notification
// overtaken by a newer completion publishes the newer answer or nothing.
func (h *Handler) PublishHostTool(change hosttools.Change) {
	publish := h.hostToolPublish()
	if h.hostTools == nil || publish == nil {
		return
	}
	publish(func() *events.HostToolView {
		state, revision, ok := h.hostTools.KnownState(change.ID, change.Host)
		if !ok {
			return nil
		}
		return &events.HostToolView{
			Host:     string(change.Host),
			Tool:     string(change.ID),
			Revision: revision,
			State: events.HostToolState{
				Version:           state.Version,
				Status:            string(state.Status),
				Error:             state.Error,
				AutoError:         state.AutoError,
				AutoSettingsError: state.AutoSettingsError,
				AutoUpdate:        state.AutoUpdate,
				AutoUpdated:       state.AutoUpdated,
			},
		}
	})
}

func writeValidationError(w http.ResponseWriter, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnprocessableEntity)
	_ = json.NewEncoder(w).Encode(map[string]string{responseErrorKey: msg})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
