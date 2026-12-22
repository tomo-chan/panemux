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

func buildTasksWithDiagnostics(host string, raw rawSnapshot, at time.Time) ([]Task, []UnreadableStateFile, map[domainagent.ID]formatReport) {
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
	Observe         func(context.Context, string, bool) (HostResult, []Task, error)
	Execution       *hostexec.Pool
	Observer        ports.HostObserver
	TaskLauncher    LaunchUseCase
	Registrations   []ports.AgentRegistration
	Hosts           func() []string
	Dial            func(name string) (Conn, error)
	RunLocal        func(ctx context.Context, script string) ([]byte, error)
	Now             func() time.Time
	Rand            io.Reader
	Summarizers     map[agent.ID]SummarizeFunc
	Logf            func(format string, args ...any)
	SummaryStore    ports.TaskSummaryStore
	ListChanged     func()
	AfterCollection func(host.Host)
	summaryPlan     *summaryPlanned
	HostTimeout     time.Duration
	RetryAfter      time.Duration
	SummaryTimeout  time.Duration
	ProbeTimeout    time.Duration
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

func newTestService(opts testOptions) *Service {
	execution := opts.Execution
	if execution == nil {
		execution = hostexec.New(hostexec.Options{
			Hosts: opts.Hosts, Dial: opts.Dial, RunLocal: opts.RunLocal, Now: opts.Now, RetryAfter: opts.RetryAfter,
		})
	}
	registrations := opts.Registrations
	if len(registrations) == 0 {
		registrations = agent.Registrations()
	}
	observer := opts.Observer
	if observer == nil {
		observer = hostlink.New(hostlink.Options{
			Registrations: registrations,
			Execution:     execution,
			Now:           opts.Now,
			Logf:          opts.Logf,
			ListChanged:   opts.ListChanged,
			HostTimeout:   opts.HostTimeout,
			ProbeTimeout:  opts.ProbeTimeout,
		})
	}
	launcher := opts.TaskLauncher
	link := &testServiceLaunchLink{}
	if launcher == nil {
		composed, err := NewTaskLauncher(TaskLauncherOptions{
			Registrations:      agent.DriverRegistrations(),
			DefaultAgent:       string(agent.Claude),
			Catalog:            execution,
			Executor:           hostlink.NewLaunchExecutor(hostlink.LaunchExecutorOptions{Execution: execution, HostTimeout: opts.HostTimeout}),
			Observer:           observer,
			ResumeLookup:       link,
			Invalidator:        link,
			ValidateRemotePath: session.ValidateRemotePath,
			Rand:               opts.Rand,
		})
		if err != nil {
			panic(err)
		}
		launcher = composed
	}
	var after func(string)
	if opts.AfterCollection != nil {
		after = func(name string) { opts.AfterCollection(host.Host(name)) }
	}
	service := New(Options{
		Observe:         opts.Observe,
		Execution:       hostlink.NewHostExecution(execution),
		Observer:        observer,
		TaskLauncher:    launcher,
		Registrations:   registrations,
		Hosts:           opts.Hosts,
		Now:             opts.Now,
		Summarizers:     opts.Summarizers,
		Logf:            opts.Logf,
		SummaryStore:    opts.SummaryStore,
		ListChanged:     opts.ListChanged,
		AfterCollection: after,
		summaryPlan:     opts.summaryPlan,
		HostTimeout:     opts.HostTimeout,
		SummaryTimeout:  opts.SummaryTimeout,
	})
	link.service = service
	testExecutionPools.Store(service, execution)
	return service
}
