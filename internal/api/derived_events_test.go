package api

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/app"
	"panemux/internal/domain/events"
	"panemux/internal/host"
	"panemux/internal/hosttools"
	"panemux/internal/session"
)

func TestDerivedEventPublishers(t *testing.T) {
	h := newTestHandler(defaultTestConfig(), session.NewManager())
	t.Cleanup(h.Close)

	// Nil publishers are inert: API-only tests embed handlers without a stream.
	h.PublishAvailability("")
	h.publishHostTool(hosttools.Change{ID: hosttools.AgmsgTool, Host: host.Local, State: hosttools.State{Status: hosttools.Installed}})

	var availability []app.Availability
	var hostName string
	h.SetAvailabilityPublisher(func(name string, items []app.Availability) {
		hostName, availability = name, items
	})
	h.PublishAvailability("")
	assert.Equal(t, "", hostName)
	require.NotEmpty(t, availability, "the registry's launch and resume capabilities are always answered")

	var view events.HostToolView
	h.SetHostToolPublisher(func(got events.HostToolView) { view = got })
	h.publishHostTool(hosttools.Change{
		ID: hosttools.CodexHookTool, Host: "gpu-box", Revision: 7,
		State: hosttools.State{Status: hosttools.Outdated, AutoUpdate: true, AutoError: "write refused"},
	})
	assert.Equal(t, events.HostToolView{
		Host: "gpu-box", Tool: "codex-hook", Revision: 7,
		State: events.HostToolState{Status: "outdated", AutoUpdate: true, AutoError: "write refused"},
	}, view)
}
