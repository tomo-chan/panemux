package server

import (
	"context"
	"io"

	"panemux/internal/adapters/hostlink"
	"panemux/internal/agent"
	"panemux/internal/app"
	"panemux/internal/hostexec"
	"panemux/internal/ports"
	"panemux/internal/session"
	"panemux/internal/tasks"
)

type serverTaskLaunchLink struct{ service *tasks.Service }

func (l *serverTaskLaunchLink) FindResumeTarget(
	ctx context.Context, host, agentName, sessionID, tmuxSession string,
) (ports.ResumeTarget, bool, error) {
	return l.service.FindResumeTarget(ctx, host, agentName, sessionID, tmuxSession)
}

func (l *serverTaskLaunchLink) InvalidateObservation(host string) {
	l.service.InvalidateObservation(host)
}

// composedTaskService gives server integration tests the same task-service
// composition as production, with the transport substituted at the execution
// pool. tasks.New itself deliberately keeps no fallback.
func composedTaskService(
	opts tasks.Options,
	dial func(string) (tasks.Conn, error),
	runLocal func(context.Context, string) ([]byte, error),
	rand io.Reader,
) *tasks.Service {
	execution := hostexec.New(hostexec.Options{
		Hosts: opts.Hosts, Dial: dial, RunLocal: runLocal, Now: opts.Now,
	})
	registrations := agent.Registrations()
	observer := hostlink.New(hostlink.Options{
		Registrations: registrations, Execution: execution, Now: opts.Now, Logf: opts.Logf,
		ListChanged: opts.ListChanged, HostTimeout: opts.HostTimeout,
	})
	link := &serverTaskLaunchLink{}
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
		panic("server test composition: " + err.Error())
	}
	opts.Execution = execution
	opts.Observer = observer
	opts.TaskLauncher = launcher
	opts.Registrations = registrations
	service := tasks.New(opts)
	link.service = service
	return service
}
