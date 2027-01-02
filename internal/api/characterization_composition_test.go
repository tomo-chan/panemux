package api_test

import (
	"context"
	"io"
	"time"

	"panemux/internal/adapters/hostlink"
	"panemux/internal/adapters/store"
	"panemux/internal/agent"
	"panemux/internal/api"
	"panemux/internal/app"
	"panemux/internal/hostexec"
	"panemux/internal/ports"
	"panemux/internal/session"
)

// characterizedTaskOptions is the small application-service input set the
// characterization harness substitutes.
type characterizedTaskOptions struct {
	Hosts func() []string
	Now   func() time.Time
	Logf  func(format string, args ...any)
}

type characterizedLaunchLink struct{ service *app.Service }

func (l *characterizedLaunchLink) FindResumeTarget(
	ctx context.Context, hostName, agentName, sessionID, tmuxSession string,
) (ports.ResumeTarget, bool, error) {
	target, found, err := l.service.FindResumeTarget(ctx, hostName, agentName, sessionID, tmuxSession)
	return target, found, err //nolint:wrapcheck // transparent composition link
}

func (l *characterizedLaunchLink) InvalidateObservation(hostName string) {
	l.service.InvalidateObservation(hostName)
}

func (l *characterizedLaunchLink) ResetProbe(hostName string) {
	l.service.ResetProbe(hostName)
}

func composedTaskService(
	opts characterizedTaskOptions,
	dial func(string) (hostexec.Conn, error),
	runLocal func(context.Context, string) ([]byte, error),
	_ io.Reader,
) *api.TaskApplication {
	execution := hostexec.New(hostexec.Options{
		Hosts: opts.Hosts, Dial: dial, RunLocal: runLocal, Now: opts.Now,
	})
	registrations := agent.Registrations()
	observer := hostlink.New(hostlink.Options{
		Registrations: registrations, Execution: execution, Now: opts.Now, Logf: opts.Logf,
	})
	link := &characterizedLaunchLink{}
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
	if err != nil {
		panic("api characterization composition: " + err.Error())
	}
	service := app.New(app.Options{
		Execution:     hostlink.NewHostExecution(execution),
		Observer:      observer,
		TaskLauncher:  launcher,
		Registrations: registrations,
		Hosts:         opts.Hosts,
		Now:           opts.Now,
		Logf:          opts.Logf,
	})
	link.service = service
	return api.NewTaskApplication(service, hostlink.NewGitInspector(execution))
}

// composedTaskRecordStore is the record-store half of the characterized
// entry composition.
func composedTaskRecordStore(path string) ports.TaskRecordStore {
	return store.NewRecordStore(path, func(agentName string) store.AgentRecordStatus {
		definition, registered := agent.Lookup(agent.ID(agentName))
		return store.AgentRecordStatus{
			Registered:    registered,
			CollectsTasks: registered && definition.Has(agent.Collect),
		}
	})
}
