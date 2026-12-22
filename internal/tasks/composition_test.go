package tasks_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"panemux/internal/adapters/hostlink"
	"panemux/internal/agent"
	"panemux/internal/app"
	"panemux/internal/host"
	"panemux/internal/hostexec"
	"panemux/internal/ports"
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

type emptyObserver struct{}

func (emptyObserver) Collect(context.Context, string, ports.HostCollectionMode) (ports.HostCollection, error) {
	return ports.HostCollection{Agents: map[string]ports.AgentCollection{}, Now: 1000}, nil
}
func (emptyObserver) StartProbe(string)                    {}
func (emptyObserver) Reprobe(string)                       {}
func (emptyObserver) CLIProbe(string) ports.CLIProbeResult { return ports.CLIProbeResult{} }
func (emptyObserver) RetainHosts([]string)                 {}
func (emptyObserver) CancelProbes()                        {}
func (emptyObserver) WaitForProbes()                       {}

func TestNewRequiresExplicitComposition(t *testing.T) {
	require.PanicsWithValue(t, "tasks: execution, observer, launcher and registrations are required", func() {
		tasks.New(tasks.Options{})
	})
}

func TestNewConvertsAfterCollectionHost(t *testing.T) {
	var observed []host.Host
	service := tasks.New(tasks.Options{
		Execution:       hostexec.New(hostexec.Options{}),
		Observer:        emptyObserver{},
		TaskLauncher:    characterizationLaunch{},
		Registrations:   agent.Registrations(),
		AfterCollection: func(name host.Host) { observed = append(observed, name) },
	})
	t.Cleanup(service.Close)

	service.Collect(context.Background())
	require.Equal(t, []host.Host{""}, observed)
}

func TestInspectGitContextRequiresAnOpenConnection(t *testing.T) {
	service := newCharacterizationService(
		answerScript(nil),
		func() time.Time { return charCollectedAt },
		func(string, ...any) {},
	)
	t.Cleanup(service.Close)

	_, err := service.InspectGitContext(context.Background(), "dev", "/repo")
	require.EqualError(t, err, "no connection to dev")
}
