package server

import (
	"context"
	"time"

	"panemux/internal/adapters/hostlink"
	"panemux/internal/adapters/localtools"
	"panemux/internal/adapters/store"
	"panemux/internal/agent"
	"panemux/internal/api"
	"panemux/internal/app"
	"panemux/internal/config"
	"panemux/internal/diagnostics"
	"panemux/internal/host"
	"panemux/internal/ports"
	"panemux/internal/session"
)

// ComposeAPIHandler builds the API handler and wires the task application
// service through the process's host adapters. Composition lives at the
// entry side so the API consumes only application, domain and port values.
func ComposeAPIHandler(cfg *config.Config, manager *session.Manager) *api.Handler {
	h := api.NewHandler(cfg, manager, localtools.New(), diagnostics.NewStore(time.Now()))
	manager.SetDiagnosticsRecorder(h.DiagnosticsRecorder())
	composeTaskApplication(h)
	return h
}

func composeTaskApplication(h *api.Handler) {
	execution := h.HostExecution()
	registrations := agent.Registrations()
	observer := hostlink.New(hostlink.Options{
		Registrations: registrations,
		Execution:     execution,
		ProbeChanged:  h.PublishAvailability,
		Diagnostics:   h.DiagnosticsRecorder(),
	})
	link := &taskLaunchLink{}
	launcher, err := app.NewTaskLauncher(app.TaskLauncherOptions{
		Registrations:      agent.DriverRegistrations(),
		DefaultAgent:       string(agent.Claude),
		Catalog:            execution,
		Executor:           hostlink.NewLaunchExecutor(hostlink.LaunchExecutorOptions{Execution: execution}),
		Observer:           observer,
		ResumeLookup:       link,
		Invalidator:        link,
		ProbeResetter:      link,
		ValidateRemotePath: session.ValidateRemotePath,
	})
	//coverage:exempt runs only if the integrated drivers disagree with the launch ports, which application tests forbid
	if err != nil {
		panic("server task composition: " + err.Error())
	}
	service := app.New(app.Options{
		Execution:            hostlink.NewHostExecution(execution),
		Observer:             observer,
		TaskLauncher:         launcher,
		Registrations:        registrations,
		Hosts:                h.TaskHostNames,
		SummaryStore:         store.NewSummaryStore(""),
		ListChanged:          h.TouchTasks,
		AvailabilityObserved: h.PublishAvailability,
		Observe:              h.ObserveHostAgent,
		Diagnostics:          h.DiagnosticsRecorder(),
		AfterCollection:      func(name string) { h.AfterHostCollection(host.Host(name)) },
	})
	link.service = service
	h.SetTaskService(api.NewTaskApplication(service, hostlink.NewGitInspector(execution)))
	h.SetTaskRecordStore(newTaskRecordStore(""))
}

// taskLaunchLink is the circular composition seam between the task
// application service and its launch use case: the launcher needs a fresh
// collection, observation invalidation and probe reset publication, while the
// service delegates the use case to the launcher. The link is filled before
// the service can serve a request.
type taskLaunchLink struct{ service *app.Service }

func (l *taskLaunchLink) FindResumeTarget(
	ctx context.Context, hostName, agentName, sessionID, tmuxSession string,
) (ports.ResumeTarget, bool, error) {
	target, found, err := l.service.FindResumeTarget(ctx, hostName, agentName, sessionID, tmuxSession)
	return target, found, err //nolint:wrapcheck // transparent composition link
}

func (l *taskLaunchLink) InvalidateObservation(hostName string) {
	l.service.InvalidateObservation(hostName)
}

func (l *taskLaunchLink) ResetProbe(hostName string) {
	l.service.ResetProbe(hostName)
}

// newTaskRecordStore composes the record store with the registry's record
// policy. The store owns the file format; this entry-side composition decides
// which registered agents collect tasks.
func newTaskRecordStore(path string) ports.TaskRecordStore {
	return store.NewRecordStore(path, func(agentName string) store.AgentRecordStatus {
		definition, registered := agent.Lookup(agent.ID(agentName))
		return store.AgentRecordStatus{
			Registered:    registered,
			CollectsTasks: registered && definition.Has(agent.Collect),
		}
	})
}
