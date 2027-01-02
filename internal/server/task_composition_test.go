package server

import (
	"context"
	"io"
	"testing"
	"time"

	"panemux/internal/adapters/hostlink"
	"panemux/internal/agent"
	"panemux/internal/api"
	"panemux/internal/app"
	"panemux/internal/hostexec"
	"panemux/internal/ports"
	"panemux/internal/session"
)

// serverTaskTestOptions is the narrow application-service input set server
// integration tests substitute.
type serverTaskTestOptions struct {
	Hosts                func() []string
	Now                  func() time.Time
	Logf                 func(format string, args ...any)
	ListChanged          func()
	ProbeChanged         func(string)
	AvailabilityObserved func(string)
	Summarizers          map[agent.ID]ports.SummarizeFunc
	HostTimeout          time.Duration
	SummaryTimeout       time.Duration
}

// composedTaskService gives server integration tests the same task-service
// composition as production, with the transport substituted at the execution
// pool.
func composedTaskService(
	opts serverTaskTestOptions,
	dial func(string) (hostexec.Conn, error),
	runLocal func(context.Context, string) ([]byte, error),
	rand io.Reader,
) *api.TaskApplication {
	execution := hostexec.New(hostexec.Options{
		Hosts: opts.Hosts, Dial: dial, RunLocal: runLocal, Now: opts.Now,
	})
	registrations := agent.Registrations()
	observer := hostlink.New(hostlink.Options{
		Registrations: registrations, Execution: execution, Now: opts.Now, Logf: opts.Logf,
		ProbeChanged: opts.ProbeChanged, HostTimeout: opts.HostTimeout,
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
		panic("server test composition: " + err.Error())
	}
	service := app.New(app.Options{
		Execution:            hostlink.NewHostExecution(execution),
		Observer:             observer,
		TaskLauncher:         launcher,
		Registrations:        registrations,
		Hosts:                opts.Hosts,
		Now:                  opts.Now,
		Logf:                 opts.Logf,
		ListChanged:          opts.ListChanged,
		AvailabilityObserved: opts.AvailabilityObserved,
		Summarizers:          opts.Summarizers,
		HostTimeout:          opts.HostTimeout,
		SummaryTimeout:       opts.SummaryTimeout,
	})
	link.service = service
	return api.NewTaskApplication(service, hostlink.NewGitInspector(execution))
}

func TestTaskLaunchLinkResetProbePublishesAvailability(t *testing.T) {
	reported := 0
	service := composedTaskService(serverTaskTestOptions{
		AvailabilityObserved: func(string) { reported++ },
	}, nil, func(context.Context, string) ([]byte, error) { return nil, nil }, nil)
	t.Cleanup(service.Close)
	link := &taskLaunchLink{service: service.Service}

	link.ResetProbe("")
	if reported != 1 {
		t.Fatalf("ResetProbe reports %d availability observations, want 1", reported)
	}
}
