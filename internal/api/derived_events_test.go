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

	var recompute func() []app.Availability
	var hostName string
	h.SetAvailabilityPublisher(func(name string, fn func() []app.Availability) {
		hostName, recompute = name, fn
	})
	h.PublishAvailability("")
	assert.Equal(t, "", hostName)
	require.NotNil(t, recompute,
		"the handler hands the recomputation to the publisher, which runs it under its serialization")
	require.NotEmpty(t, recompute(), "the registry's launch and resume capabilities are always answered")
}
