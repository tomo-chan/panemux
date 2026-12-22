package hostagent

import (
	"context"
	"errors"
	"time"

	"panemux/internal/adapters/hostlink"
	"panemux/internal/agent"
	"panemux/internal/app"
	domainagent "panemux/internal/domain/agent"
	"panemux/internal/hostexec"
	"panemux/internal/tasks"
)

type observationTestLaunch struct{}

func (observationTestLaunch) Launch(context.Context, app.LaunchRequest) (app.Launched, error) {
	return app.Launched{}, errors.New("launch is outside the hostagent observation fixture")
}
func (observationTestLaunch) Resume(context.Context, string, string, string) (app.Launched, error) {
	return app.Launched{}, errors.New("resume is outside the hostagent observation fixture")
}
func (observationTestLaunch) CanLaunch(string) bool  { return false }
func (observationTestLaunch) LaunchAgents() []string { return nil }

func newObservationTestService(
	runLocal func(context.Context, string) ([]byte, error), now func() time.Time,
) *tasks.Service {
	execution := hostexec.New(hostexec.Options{RunLocal: runLocal, Now: now})
	observer := hostlink.New(hostlink.Options{
		Registrations: agent.Registrations(),
		Execution:     execution,
		Now:           now,
	})
	return tasks.New(tasks.Options{
		Execution:     execution,
		Observer:      observer,
		TaskLauncher:  observationTestLaunch{},
		Registrations: agent.Registrations(),
		Now:           now,
	})
}

func observeLocal(service *tasks.Service) func(context.Context, bool) domainagent.Observation {
	return func(ctx context.Context, full bool) domainagent.Observation {
		return service.ReadLocalObservation(ctx, full)
	}
}
