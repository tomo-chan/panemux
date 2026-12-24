package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/agent"
	domainagent "panemux/internal/domain/agent"
	"panemux/internal/ports"
)

type registrationCollectionDriver struct{}

func (registrationCollectionDriver) Sections() []ports.CollectSection { return nil }
func (registrationCollectionDriver) ProcessHints() []string           { return nil }
func (registrationCollectionDriver) NewCollection() ports.AgentCollection {
	return nil
}
func (registrationCollectionDriver) StateNote(ports.StateNoteInput) string { return "" }

type registrationSummarySource struct{}

func (registrationSummarySource) ValidSummarySessionID(string) bool { return true }
func (registrationSummarySource) LogScript(string, ports.LogVersion) (string, error) {
	return "", nil
}
func (registrationSummarySource) Excerpt([]byte, string) (string, bool, error) {
	return "", false, nil
}
func (registrationSummarySource) SourceVersion() string { return "" }

type registrationSummaryRunner struct{}

func (registrationSummaryRunner) RunnerVersion() string                { return "" }
func (registrationSummaryRunner) UnexpectedModelWarning(string) string { return "" }
func (registrationSummaryRunner) NewSummarizer() ports.SummarizeFunc {
	return func(context.Context, string) (ports.Summary, error) { return ports.Summary{}, nil }
}

type registrationExecution struct{ err error }

func (e registrationExecution) Run(context.Context, string, string, ...string) ([]byte, error) {
	return nil, e.err
}
func (registrationExecution) ValidateHost(string) error { return nil }
func (registrationExecution) Reconnect(string) error    { return nil }
func (registrationExecution) Forget(string)             {}
func (registrationExecution) Retain([]string)           {}
func (registrationExecution) Close()                    {}

type registrationLaunch struct{}

func (registrationLaunch) Launch(context.Context, LaunchRequest) (Launched, error) {
	return Launched{}, nil
}
func (registrationLaunch) Resume(context.Context, string, string, string) (Launched, error) {
	return Launched{}, nil
}
func (registrationLaunch) CanLaunch(string) bool  { return false }
func (registrationLaunch) LaunchAgents() []string { return nil }

func registrationWithSummary(id string) ports.AgentRegistration {
	return ports.AgentRegistration{
		ID:            id,
		SummarySource: registrationSummarySource{},
		SummaryRunner: registrationSummaryRunner{},
	}
}

func defaultRegistrationWithSummary(id string) ports.AgentRegistration {
	registration := registrationWithSummary(id)
	registration.DefaultSummary = true
	return registration
}

func TestValidateRegistrationSet(t *testing.T) {
	for _, tt := range []struct {
		name          string
		want          string
		registrations []ports.AgentRegistration
	}{
		{name: "none", want: "no agent registrations"},
		{
			name:          "invalid ID",
			registrations: []ports.AgentRegistration{{ID: "1bad"}},
			want:          `invalid agent registration ID "1bad"`,
		},
		{
			name: "duplicate",
			registrations: []ports.AgentRegistration{
				{ID: "first"}, {ID: "first"},
			},
			want: `agent registration "first" is present twice`,
		},
		{
			name: "source without runner",
			registrations: []ports.AgentRegistration{
				{ID: "first", SummarySource: registrationSummarySource{}},
			},
			want: `agent registration "first" has only half of its summary capability`,
		},
		{
			name: "runner without source",
			registrations: []ports.AgentRegistration{
				{ID: "first", SummaryRunner: registrationSummaryRunner{}},
			},
			want: `agent registration "first" has only half of its summary capability`,
		},
		{
			name:          "default without summary",
			registrations: []ports.AgentRegistration{{ID: "first", DefaultSummary: true}},
			want:          `agent registration "first" marks the default summary without the summary capability`,
		},
		{
			name: "two defaults",
			registrations: []ports.AgentRegistration{
				defaultRegistrationWithSummary("first"), defaultRegistrationWithSummary("second"),
			},
			want: `agent registrations "first" and "second" both mark the default summary`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.EqualError(t, validateRegistrationSet(tt.registrations), tt.want)
		})
	}
	assert.NoError(t, validateRegistrationSet([]ports.AgentRegistration{
		{ID: "board-only"}, defaultRegistrationWithSummary("first"),
	}))
}

func TestNewRequiresExplicitCompositionAndValidRegistrations(t *testing.T) {
	require.PanicsWithValue(t, "app: task service requires execution, observer and launch use case", func() {
		New(Options{})
	})
	require.PanicsWithValue(t, `app: invalid agent registration ID "1bad"`, func() {
		New(Options{
			Execution:     registrationExecution{},
			Observer:      &fakeObserver{},
			TaskLauncher:  registrationLaunch{},
			Registrations: []ports.AgentRegistration{{ID: "1bad"}},
		})
	})
}

func validRegistrationOptions() Options {
	return Options{
		Execution:     registrationExecution{},
		Observer:      &fakeObserver{},
		TaskLauncher:  registrationLaunch{},
		Registrations: []ports.AgentRegistration{{ID: "first"}},
	}
}

func TestNewAppliesOnlyTheZeroHostTimeoutDefault(t *testing.T) {
	opts := validRegistrationOptions()
	service := New(opts)
	t.Cleanup(service.Close)
	assert.Equal(t, defaultHostTimeout, service.opts.HostTimeout)

	opts = validRegistrationOptions()
	opts.HostTimeout = time.Millisecond
	service = New(opts)
	t.Cleanup(service.Close)
	assert.Equal(t, time.Millisecond, service.opts.HostTimeout)
}

func TestRegistrationCapabilitiesFollowThePortsInRegistryOrder(t *testing.T) {
	registration := ports.AgentRegistration{
		ID:            "first",
		Board:         &ports.BoardProcessRule{},
		Task:          &ports.TaskProcessRule{},
		Collection:    registrationCollectionDriver{},
		Launch:        fakeLaunchDriver{},
		Resume:        fakeResumeDriver{},
		Workdir:       true,
		SummarySource: registrationSummarySource{},
		SummaryRunner: registrationSummaryRunner{},
	}
	assert.Equal(t, []domainagent.Capability{
		domainagent.Detect, domainagent.Collect, domainagent.Launch, domainagent.Resume,
		domainagent.Workdir, domainagent.Summary, domainagent.Board,
	}, registrationCapabilities(registration))
	assert.True(t, registrationHas(registration, domainagent.Summary))
	assert.False(t, registrationHas(registration, domainagent.Usage))
	assert.Empty(t, registrationCapabilities(ports.AgentRegistration{ID: "empty"}))
}

func TestCollectAdaptersSkipRegistrationsWithoutCollection(t *testing.T) {
	registrations := []ports.AgentRegistration{
		{ID: "board-only"},
		{ID: "first", Collection: registrationCollectionDriver{}},
		{ID: "second", Collection: registrationCollectionDriver{}},
	}
	adapters := collectAdapters(registrations)
	require.Len(t, adapters, 2)
	assert.Equal(t, domainagent.ID("first"), adapters[0].id)
	assert.Equal(t, domainagent.ID("second"), adapters[1].id)
}

func TestDefaultSummaryAgentIsTheFirstSummaryRegistration(t *testing.T) {
	service := &Service{registrations: []ports.AgentRegistration{
		{ID: "board-only"}, registrationWithSummary("first"), registrationWithSummary("second"),
	}}
	assert.Equal(t, "first", service.defaultSummaryAgent())
	assert.Empty(t, (&Service{}).defaultSummaryAgent())
}

func TestDefaultSummaryAgentPrefersTheDeclaredLegacyDefault(t *testing.T) {
	legacy := defaultRegistrationWithSummary("second")
	service := &Service{registrations: []ports.AgentRegistration{
		registrationWithSummary("first"), legacy,
	}}
	assert.Equal(t, "second", service.defaultSummaryAgent())
}

func TestIntegratedDefaultSummaryAgentRemainsTheLegacyAgent(t *testing.T) {
	service := &Service{registrations: agent.DriverRegistrations()}
	assert.Equal(t, string(agent.Claude), service.defaultSummaryAgent())
}

func TestRunHostScriptShapesExecutionErrors(t *testing.T) {
	for _, tt := range []struct {
		name string
		err  error
		want string
	}{
		{
			name: "timeout",
			err:  &ports.HostRunError{Err: context.DeadlineExceeded, TimedOut: true},
			want: "conversation log read on build-box did not finish within 30ms",
		},
		{
			name: "remote command failure",
			err:  &ports.HostRunError{Err: errors.New("exit status 1")},
			want: "run conversation log read on build-box: exit status 1",
		},
		{name: "connection setup", err: errors.New("dial refused"), want: "dial refused"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			service := &Service{
				execution: registrationExecution{err: tt.err},
				opts:      Options{HostTimeout: 30 * time.Millisecond},
			}
			_, err := service.runHostScript(context.Background(), "build-box", "script", "conversation log read")
			require.EqualError(t, err, tt.want)
		})
	}
}
