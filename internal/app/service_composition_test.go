package app

import (
	"context"
	"io"
	"sync"
	"time"

	"panemux/internal/adapters/hostlink"
	"panemux/internal/agent"
	domainagent "panemux/internal/domain/agent"
	"panemux/internal/host"
	"panemux/internal/hostexec"
	"panemux/internal/ports"
	"panemux/internal/session"
)

// Conn is the command connection type the test execution pool dials.
type Conn = hostexec.Conn

const (
	AgentClaude = string(agent.Claude)
	AgentCodex  = string(agent.Codex)
	AgentDevin  = string(agent.Devin)
)

const pingTimeout = 5 * time.Second

var summaryPlan = mustTestSummaryPlan()

func mustTestSummaryPlan() summaryPlanned {
	plan, err := newSummaryPlan(agent.Registrations(), summaryAdapters(agent.Registrations()))
	if err != nil {
		panic(err)
	}
	return plan
}

func buildTasks(host string, raw rawSnapshot, at time.Time) []Task {
	return deriveTasks(agent.Registrations(), host, raw, at)
}

func buildTasksWithDiagnostics(
	host string, raw rawSnapshot, at time.Time,
) ([]Task, []UnreadableStateFile, map[domainagent.ID]formatReport) {
	return deriveTasksWithDiagnostics(agent.Registrations(), host, raw, at)
}

func buildLiveTasks(host string, raw rawSnapshot, at time.Time) []Task {
	return deriveLiveTasks(agent.Registrations(), host, raw, at)
}

var testExecutionPools sync.Map

func runLocal(ctx context.Context, script string) ([]byte, error) {
	return hostexec.RunLocal(ctx, script)
}

func (s *Service) openConn(name string) Conn {
	pool, ok := testExecutionPools.Load(s)
	if !ok {
		return nil
	}
	return pool.(*hostexec.Pool).Current(name)
}

// testOptions keeps the pre-move service test inputs in one place. The
// helper composes real ports around them; production New has no such
// fallback. Tests can still substitute every port explicitly.
type testOptions struct {
	Rand                 io.Reader
	SummaryStore         ports.TaskSummaryStore
	Observer             ports.HostObserver
	TaskLauncher         LaunchUseCase
	Diagnostics          ports.DiagnosticsRecorder
	Summarizers          map[agent.ID]SummarizeFunc
	Logf                 func(format string, args ...any)
	Dial                 func(name string) (Conn, error)
	RunLocal             func(ctx context.Context, script string) ([]byte, error)
	Now                  func() time.Time
	summaryPlan          *summaryPlanned
	Observe              func(context.Context, string, bool) (HostResult, []Task, error)
	Hosts                func() []string
	Execution            *hostexec.Pool
	ListChanged          func()
	AvailabilityObserved func(string)
	ProbeChanged         func(string)
	AfterCollection      func(host.Host)
	Registrations        []ports.AgentRegistration
	HostTimeout          time.Duration
	RetryAfter           time.Duration
	SummaryTimeout       time.Duration
	ProbeTimeout         time.Duration
}

type testServiceLaunchLink struct{ service *Service }

func (l *testServiceLaunchLink) FindResumeTarget(
	ctx context.Context, host, agentName, sessionID, tmuxSession string,
) (ports.ResumeTarget, bool, error) {
	target, found, err := l.service.FindResumeTarget(ctx, host, agentName, sessionID, tmuxSession)
	return target, found, err
}

func (l *testServiceLaunchLink) InvalidateObservation(host string) {
	l.service.InvalidateObservation(host)
}

func (l *testServiceLaunchLink) ResetProbe(host string) {
	l.service.ResetProbe(host)
}

func newTestExecution(opts testOptions) *hostexec.Pool {
	if opts.Execution != nil {
		return opts.Execution
	}
	return hostexec.New(hostexec.Options{
		Hosts: opts.Hosts, Dial: opts.Dial, RunLocal: opts.RunLocal, Now: opts.Now, RetryAfter: opts.RetryAfter,
	})
}

func newTestObserver(
	opts testOptions, execution *hostexec.Pool, registrations []ports.AgentRegistration,
) ports.HostObserver {
	if opts.Observer != nil {
		return opts.Observer
	}
	return hostlink.New(hostlink.Options{
		Registrations: registrations,
		Execution:     execution,
		Now:           opts.Now,
		Logf:          opts.Logf,
		ProbeChanged:  opts.ProbeChanged,
		HostTimeout:   opts.HostTimeout,
		ProbeTimeout:  opts.ProbeTimeout,
	})
}

func newTestServiceLauncher(
	opts testOptions, execution *hostexec.Pool, observer ports.HostObserver, link *testServiceLaunchLink,
) LaunchUseCase {
	if opts.TaskLauncher != nil {
		return opts.TaskLauncher
	}
	composed, err := NewTaskLauncher(TaskLauncherOptions{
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
		Rand:               opts.Rand,
	})
	if err != nil {
		panic(err)
	}
	return composed
}

func newTestService(opts testOptions) *Service {
	execution := newTestExecution(opts)
	registrations := opts.Registrations
	if len(registrations) == 0 {
		registrations = agent.Registrations()
	}
	observer := newTestObserver(opts, execution, registrations)
	link := &testServiceLaunchLink{}
	launcher := newTestServiceLauncher(opts, execution, observer, link)
	var after func(string)
	if opts.AfterCollection != nil {
		after = func(name string) { opts.AfterCollection(host.Host(name)) }
	}
	service := New(Options{
		Observe:              opts.Observe,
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
		summaryPlan:          opts.summaryPlan,
		HostTimeout:          opts.HostTimeout,
		SummaryTimeout:       opts.SummaryTimeout,
	})
	link.service = service
	testExecutionPools.Store(service, execution)
	return service
}
