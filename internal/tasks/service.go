// Package tasks is the API-facing compatibility shell over the task-board
// application service. The use cases live in internal/app; this package
// keeps the API's type and construction names until the API is split.
package tasks

import (
	"context"
	"fmt"
	"time"

	"panemux/internal/adapters/hostlink"
	"panemux/internal/agent"
	"panemux/internal/app"
	"panemux/internal/host"
	"panemux/internal/hostexec"
	"panemux/internal/ports"
	"panemux/internal/session"
)

// Conn is the command adapter used by the shared execution pool.
type Conn = hostexec.Conn

// Options configures the application service. Execution, Observer,
// TaskLauncher and Registrations are required; composition owns them.
type Options struct {
	SummaryStore ports.TaskSummaryStore
	Observer     ports.HostObserver
	TaskLauncher app.LaunchUseCase
	// AfterCollection receives a successful collection; consumers own background work.
	AfterCollection func(host.Host)
	Now             func() time.Time
	Hosts           func() []string
	Logf            func(format string, args ...any)
	Summarizers     map[agent.ID]SummarizeFunc
	Execution       *hostexec.Pool
	Observe         func(context.Context, string, bool) (HostResult, []Task, error)
	ListChanged     func()
	Registrations   []ports.AgentRegistration
	HostTimeout     time.Duration
	// SummaryTimeout bounds one summarizer call.
	SummaryTimeout time.Duration
}

// Service is the compatibility shell around the application service. Its
// embedded value promotes the task use cases; the shell retains only the
// transport-specific git-context lookup the API still consumes.
type Service struct {
	*app.Service
	execution *hostexec.Pool
}

// New returns a Service. It deliberately has no adapter fallback: callers
// compose the execution pool, observer, launcher and registrations.
func New(opts Options) *Service {
	if opts.Execution == nil || opts.Observer == nil || opts.TaskLauncher == nil || len(opts.Registrations) == 0 {
		panic("tasks: execution, observer, launcher and registrations are required")
	}
	var after func(string)
	if opts.AfterCollection != nil {
		after = func(name string) { opts.AfterCollection(host.Host(name)) }
	}
	return &Service{
		Service: app.New(app.Options{
			Observe:         opts.Observe,
			Execution:       hostlink.NewHostExecution(opts.Execution),
			Observer:        opts.Observer,
			TaskLauncher:    opts.TaskLauncher,
			Registrations:   opts.Registrations,
			Hosts:           opts.Hosts,
			Now:             opts.Now,
			Summarizers:     opts.Summarizers,
			Logf:            opts.Logf,
			SummaryStore:    opts.SummaryStore,
			ListChanged:     opts.ListChanged,
			AfterCollection: after,
			HostTimeout:     opts.HostTimeout,
			SummaryTimeout:  opts.SummaryTimeout,
		}),
		execution: opts.Execution,
	}
}

// InspectGitContext resolves Git metadata for cwd on a remote host over the
// host's collection connection. It never dials: a host with no connection
// open reports an error, and the next collection sets one up.
func (s *Service) InspectGitContext(ctx context.Context, hostName, cwd string) (session.GitContext, error) {
	conn := s.execution.Current(hostName)
	if conn == nil {
		return session.GitContext{}, fmt.Errorf("no connection to %s", hostName)
	}
	gitCtx, err := conn.InspectGitContext(ctx, cwd)
	if err != nil {
		return session.GitContext{}, fmt.Errorf("inspect git context on %s: %w", hostName, err)
	}
	return gitCtx, nil
}
