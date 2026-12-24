package app

import (
	"errors"
	"fmt"

	domainagent "panemux/internal/domain/agent"
	"panemux/internal/ports"
)

// registrationCapabilities derives the same capability declaration the agent
// registry derives from a registration, in the registry's order.
func registrationCapabilities(r ports.AgentRegistration) []domainagent.Capability {
	var capabilities []domainagent.Capability
	add := func(c domainagent.Capability) { capabilities = append(capabilities, c) }
	if r.Board != nil || r.Task != nil {
		add(domainagent.Detect)
	}
	if r.Collection != nil {
		add(domainagent.Collect)
	}
	if r.Launch != nil {
		add(domainagent.Launch)
	}
	if r.Resume != nil {
		add(domainagent.Resume)
	}
	if r.Workdir {
		add(domainagent.Workdir)
	}
	if r.SummarySource != nil {
		add(domainagent.Summary)
	}
	if r.Board != nil {
		add(domainagent.Board)
	}
	return capabilities
}

func registrationHas(r ports.AgentRegistration, capability domainagent.Capability) bool {
	for _, c := range registrationCapabilities(r) {
		if c == capability {
			return true
		}
	}
	return false
}

func registrationByID(registrations []ports.AgentRegistration, id domainagent.ID) (ports.AgentRegistration, bool) {
	for _, registration := range registrations {
		if registration.ID == string(id) {
			return registration, true
		}
	}
	return ports.AgentRegistration{}, false
}

func validateRegistrationSet(registrations []ports.AgentRegistration) error {
	if len(registrations) == 0 {
		return errors.New("no agent registrations")
	}
	seen := map[string]bool{}
	defaultSummary := ""
	for _, registration := range registrations {
		if !domainagent.ValidAgentID(registration.ID) {
			return fmt.Errorf("invalid agent registration ID %q", registration.ID)
		}
		if seen[registration.ID] {
			return fmt.Errorf("agent registration %q is present twice", registration.ID)
		}
		seen[registration.ID] = true
		if (registration.SummarySource == nil) != (registration.SummaryRunner == nil) {
			return fmt.Errorf("agent registration %q has only half of its summary capability", registration.ID)
		}
		if registration.DefaultSummary {
			if registration.SummarySource == nil {
				return fmt.Errorf("agent registration %q marks the default summary without the summary capability", registration.ID)
			}
			if defaultSummary != "" {
				return fmt.Errorf("agent registrations %q and %q both mark the default summary", defaultSummary, registration.ID)
			}
			defaultSummary = registration.ID
		}
	}
	return nil
}
