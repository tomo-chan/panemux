package hostagent

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/adapters/hostlink"
	"panemux/internal/agent"
	"panemux/internal/app"
	domainagent "panemux/internal/domain/agent"
	"panemux/internal/hostexec"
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
) *app.Service {
	return newObservationTestServiceWithAvailability(runLocal, now, nil)
}

func newObservationTestServiceWithAvailability(
	runLocal func(context.Context, string) ([]byte, error), now func() time.Time,
	availabilityObserved func(string),
) *app.Service {
	execution := hostexec.New(hostexec.Options{RunLocal: runLocal, Now: now})
	observer := hostlink.New(hostlink.Options{
		Registrations: agent.Registrations(),
		Execution:     execution,
		Now:           now,
	})
	return app.New(app.Options{
		Execution:            hostlink.NewHostExecution(execution),
		Observer:             observer,
		TaskLauncher:         observationTestLaunch{},
		Registrations:        agent.Registrations(),
		Now:                  now,
		AvailabilityObserved: availabilityObserved,
	})
}

func observeLocal(service *app.Service) func(context.Context, bool) domainagent.Observation {
	return func(ctx context.Context, full bool) domainagent.Observation {
		return service.ReadLocalObservation(ctx, full)
	}
}

func TestNewObservationServiceComposesTheServeShape(t *testing.T) {
	service, err := newObservationService()
	require.NoError(t, err)
	require.NotNil(t, service)
	t.Cleanup(service.Close)
}

func TestServeLaunchLinkForwardsResumeLookupInvalidationAndProbeReset(t *testing.T) {
	reported := 0
	service := newObservationTestServiceWithAvailability(func(_ context.Context, script string) ([]byte, error) {
		return syntheticCollection(script), nil
	}, nil, func(string) { reported++ })
	t.Cleanup(service.Close)
	link := &serveLaunchLink{service: service}

	target, found, err := link.FindResumeTarget(context.Background(), "", "claude", "missing", "task-missing")
	require.NoError(t, err)
	assert.False(t, found)
	assert.Empty(t, target.CWD)

	link.InvalidateObservation("")
	assert.Equal(t, uint64(1), service.ObservationRevision(""))

	reported = 0
	link.ResetProbe("")
	assert.Equal(t, 1, reported)
}

func TestObserveApplicationAdaptsTheConcreteObservation(t *testing.T) {
	service := newObservationTestService(func(_ context.Context, script string) ([]byte, error) {
		return syntheticCollection(script), nil
	}, nil)
	t.Cleanup(service.Close)

	observation := observeApplication(service)(context.Background(), false)
	result, tasks := observation.Snapshot("alias")
	require.Equal(t, domainagent.HostOK, result.Status)
	assert.Empty(t, tasks)
}
