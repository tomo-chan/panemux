package api

import (
	"context"
	"io"

	"panemux/internal/adapters/hostlink"
	"panemux/internal/agent"
	"panemux/internal/app"
	"panemux/internal/hostexec"
	"panemux/internal/session"
	"panemux/internal/tasks"
)

// composedTaskService assembles the compatibility service the same way
// production does, with the test's execution transport substituted at the
// execution-pool port. It intentionally has no fallback inside tasks.New.
func composedTaskService(
	opts tasks.Options,
	dial func(string) (tasks.Conn, error),
	runLocal func(context.Context, string) ([]byte, error),
	rand io.Reader,
) *tasks.Service {
	execution := hostexec.New(hostexec.Options{
		Hosts:    opts.Hosts,
		Dial:     dial,
		RunLocal: runLocal,
		Now:      opts.Now,
	})
	return composedTaskServiceWithExecution(opts, execution, rand)
}

func composedTaskServiceWithExecution(opts tasks.Options, execution *hostexec.Pool, rand io.Reader) *tasks.Service {
	registrations := agent.Registrations()
	observer := hostlink.New(hostlink.Options{
		Registrations: registrations,
		Execution:     execution,
		Now:           opts.Now,
		Logf:          opts.Logf,
		ListChanged:   opts.ListChanged,
		HostTimeout:   opts.HostTimeout,
	})
	link := &taskLaunchLink{}
	launcher, err := app.NewTaskLauncher(app.TaskLauncherOptions{
		Registrations:      agent.DriverRegistrations(),
		DefaultAgent:       tasks.AgentClaude,
		Catalog:            execution,
		Executor:           hostlink.NewLaunchExecutor(hostlink.LaunchExecutorOptions{Execution: execution, HostTimeout: opts.HostTimeout}),
		Observer:           observer,
		ResumeLookup:       link,
		Invalidator:        link,
		ValidateRemotePath: session.ValidateRemotePath,
		Rand:               rand,
	})
	if err != nil {
		panic("api test composition: " + err.Error())
	}
	opts.Execution = execution
	opts.Observer = observer
	opts.TaskLauncher = launcher
	opts.Registrations = registrations
	service := tasks.New(opts)
	link.service = service
	return service
}
