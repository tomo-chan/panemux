package api

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"panemux/internal/adapters/hostlink"
	"panemux/internal/adapters/localtools"
	"panemux/internal/adapters/store"
	"panemux/internal/agent"
	"panemux/internal/app"
	"panemux/internal/config"
	"panemux/internal/diagnostics"
	"panemux/internal/domain/events"
	"panemux/internal/host"
	"panemux/internal/hostexec"
	"panemux/internal/ports"
	"panemux/internal/session"
)

func TestNewHandlerRequiresLocalWorkspaceTools(t *testing.T) {
	require.PanicsWithValue(t, "api.NewHandler: local workspace tools are required", func() {
		NewHandler(&config.Config{}, session.NewManager(), nil, nil)
	})
}

func TestNewHandlerRequiresDiagnostics(t *testing.T) {
	require.PanicsWithValue(t, "api.NewHandler: diagnostics are required", func() {
		NewHandler(&config.Config{}, session.NewManager(), localtools.New(), nil)
	})
}

// newTestHandler preserves the handler construction the task-route tests had
// when NewHandler itself composed the collector. Production composition now
// lives in internal/server; tests that substitute transport replace this
// service with their own through SetTaskService.
func newTestHandler(cfg *config.Config, manager *session.Manager) *Handler {
	h := NewHandler(cfg, manager, localtools.New(), diagnostics.NewStore(time.Now()))
	h.SetTaskService(composedTaskServiceWithExecution(taskServiceOptions(h), h.execution, nil))
	h.SetTaskRecordStore(newTaskRecordStore(""))
	return h
}

// localToolsTestStub overrides selected port methods while delegating the
// rest to the real local adapter the test handler was composed with.
type localToolsTestStub struct {
	ports.LocalWorkspaceTools
	gitAvailableErr error
}

func (s localToolsTestStub) GitAvailable() error {
	if s.gitAvailableErr != nil {
		return s.gitAvailableErr
	}
	return s.LocalWorkspaceTools.GitAvailable()
}

// taskServiceTestOptions is the narrow set of application-service inputs the
// API tests substitute. It keeps the former test composition shape without
// re-exporting application construction through a production package.
type taskServiceTestOptions struct {
	SummaryStore         ports.TaskSummaryStore
	Diagnostics          ports.DiagnosticsRecorder
	AfterCollection      func(host.Host)
	Now                  func() time.Time
	Hosts                func() []string
	Logf                 func(format string, args ...any)
	Summarizers          map[agent.ID]ports.SummarizeFunc
	ListChanged          func()
	AvailabilityObserved func(string)
	ProbeChanged         func(string)
	HostTimeout          time.Duration
	SummaryTimeout       time.Duration
}

// taskServiceOptions is the production-shaped collector configuration for
// tests that exercise the handler's integration with host-tool maintenance.
func taskServiceOptions(h *Handler) taskServiceTestOptions {
	return taskServiceTestOptions{
		Hosts:                h.taskHostNames,
		Diagnostics:          h.DiagnosticsRecorder(),
		SummaryStore:         store.NewSummaryStore(""),
		AfterCollection:      func(target host.Host) { h.hostTools.AfterCollection(target) },
		ListChanged:          func() { h.touched(events.TopicTasks) },
		AvailabilityObserved: h.PublishAvailability,
		ProbeChanged:         h.PublishAvailability,
	}
}

// taskLaunchLinkService is the part of the application service the launch
// composition link needs.
type taskLaunchLinkService interface {
	FindResumeTarget(context.Context, string, string, string, string) (ports.ResumeTarget, bool, error)
	InvalidateObservation(string)
	ResetProbe(string)
}

// taskLaunchLink is the test copy of the circular composition seam between
// the application service and its launch use case.
type taskLaunchLink struct{ service taskLaunchLinkService }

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

// composedTaskService assembles the application service the same way
// production does, with the test's execution transport substituted at the
// execution-pool port.
func composedTaskService(
	opts taskServiceTestOptions,
	dial func(string) (hostexec.Conn, error),
	runLocal func(context.Context, string) ([]byte, error),
	rand io.Reader,
) *TaskApplication {
	execution := hostexec.New(hostexec.Options{
		Hosts:    opts.Hosts,
		Dial:     dial,
		RunLocal: runLocal,
		Now:      opts.Now,
	})
	return composedTaskServiceWithExecution(opts, execution, rand)
}

func composedTaskServiceWithExecution(
	opts taskServiceTestOptions, execution *hostexec.Pool, rand io.Reader,
) *TaskApplication {
	registrations := agent.Registrations()
	observer := hostlink.New(hostlink.Options{
		Registrations: registrations,
		Execution:     execution,
		Now:           opts.Now,
		Logf:          opts.Logf,
		ProbeChanged:  opts.ProbeChanged,
		HostTimeout:   opts.HostTimeout,
	})
	link := &taskLaunchLink{}
	launcher, err := app.NewTaskLauncher(app.TaskLauncherOptions{
		Registrations: agent.DriverRegistrations(),
		DefaultAgent:  string(agent.Claude),
		Catalog:       execution,
		Executor: hostlink.NewLaunchExecutor(hostlink.LaunchExecutorOptions{
			Execution: execution, HostTimeout: opts.HostTimeout,
		}),
		Observer:           observer,
		ResumeLookup:       link,
		Invalidator:        link,
		ProbeResetter:      link,
		ValidateRemotePath: session.ValidateRemotePath,
		Rand:               rand,
	})
	if err != nil {
		panic("api test composition: " + err.Error())
	}
	var after func(string)
	if opts.AfterCollection != nil {
		after = func(name string) { opts.AfterCollection(host.Host(name)) }
	}
	service := app.New(app.Options{
		Execution:            hostlink.NewHostExecution(execution),
		Observer:             observer,
		TaskLauncher:         launcher,
		Diagnostics:          opts.Diagnostics,
		Registrations:        registrations,
		Hosts:                opts.Hosts,
		Now:                  opts.Now,
		Summarizers:          opts.Summarizers,
		Logf:                 opts.Logf,
		SummaryStore:         opts.SummaryStore,
		ListChanged:          opts.ListChanged,
		AvailabilityObserved: opts.AvailabilityObserved,
		AfterCollection:      after,
		HostTimeout:          opts.HostTimeout,
		SummaryTimeout:       opts.SummaryTimeout,
	})
	link.service = service
	return NewTaskApplication(service, hostlink.NewGitInspector(execution))
}

// newTaskRecordStore composes a test record store with the registry's record
// policy, matching the entry-side production composition.
func newTaskRecordStore(path string) ports.TaskRecordStore {
	return store.NewRecordStore(path, func(agentName string) store.AgentRecordStatus {
		definition, registered := agent.Lookup(agent.ID(agentName))
		return store.AgentRecordStatus{
			Registered:    registered,
			CollectsTasks: registered && definition.Has(agent.Collect),
		}
	})
}
