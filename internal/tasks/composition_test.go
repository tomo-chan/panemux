package tasks_test

import (
	"context"
	"errors"
	"time"

	"panemux/internal/adapters/hostlink"
	"panemux/internal/agent"
	"panemux/internal/app"
	"panemux/internal/hostexec"
	"panemux/internal/tasks"
)

type characterizationLaunch struct{}

func (characterizationLaunch) Launch(context.Context, app.LaunchRequest) (app.Launched, error) {
	return app.Launched{}, errors.New("launch is outside the characterization fixture")
}
func (characterizationLaunch) Resume(context.Context, string, string, string) (app.Launched, error) {
	return app.Launched{}, errors.New("resume is outside the characterization fixture")
}
func (characterizationLaunch) CanLaunch(string) bool  { return false }
func (characterizationLaunch) LaunchAgents() []string { return nil }

func newCharacterizationService(
	runLocal func(context.Context, string) ([]byte, error), now func() time.Time, logf func(string, ...any),
) *tasks.Service {
	execution := hostexec.New(hostexec.Options{RunLocal: runLocal, Now: now})
	observer := hostlink.New(hostlink.Options{
		Registrations: agent.Registrations(),
		Execution:     execution,
		Now:           now,
		Logf:          logf,
	})
	return tasks.New(tasks.Options{
		Execution:     execution,
		Observer:      observer,
		TaskLauncher:  characterizationLaunch{},
		Registrations: agent.Registrations(),
		Now:           now,
		Logf:          logf,
	})
}
