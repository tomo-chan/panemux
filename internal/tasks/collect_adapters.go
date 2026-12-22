package tasks

import (
	"panemux/internal/agent"
	"panemux/internal/ports"
)

// collectAdapters is every collection port the integrated drivers register,
// in registry order. The task core receives the ports from the registry and
// does not enumerate vendor packages itself.
// TestCollectAdapters_MatchTheRegistry keeps the ports and the registry's
// declarations in step.
func collectAdapters() []registeredCollect {
	var out []registeredCollect
	for _, registration := range agent.DriverRegistrations() {
		if registration.Collection != nil {
			out = append(out, registeredCollect{id: agent.ID(registration.ID), adapter: registration.Collection})
		}
	}
	return out
}

// registeredCollect is one entry of collectAdapters.
type registeredCollect struct {
	adapter ports.CollectionDriver
	id      agent.ID
}
