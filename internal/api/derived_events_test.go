package api

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"panemux/internal/app"
	"panemux/internal/session"
)

func TestDerivedEventPublishers(t *testing.T) {
	h := newTestHandler(defaultTestConfig(), session.NewManager())
	t.Cleanup(h.Close)

	// Nil publishers are inert: API-only tests embed handlers without a stream.
	h.PublishAvailability("")

	var availability []app.Availability
	var hostName string
	h.SetAvailabilityPublisher(func(name string, items []app.Availability) {
		hostName, availability = name, items
	})
	h.PublishAvailability("")
	assert.Equal(t, "", hostName)
	require.NotEmpty(t, availability, "the registry's launch and resume capabilities are always answered")
}
