package app

import (
	domainagent "panemux/internal/domain/agent"
	"panemux/internal/ports"
)

// collectAdapters is every collection port in registrations, in registration
// order. The application receives the ports from composition and does not
// enumerate vendor packages itself.
func collectAdapters(registrations []ports.AgentRegistration) []registeredCollect {
	var out []registeredCollect
	for _, registration := range registrations {
		if registration.Collection != nil {
			out = append(out, registeredCollect{id: domainagent.ID(registration.ID), adapter: registration.Collection})
		}
	}
	return out
}

// registeredCollect is one entry of collectAdapters.
type registeredCollect struct {
	adapter ports.CollectionDriver
	id      domainagent.ID
}
