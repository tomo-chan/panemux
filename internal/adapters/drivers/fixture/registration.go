//go:build panemux_fixture_agent

package fixture

import "panemux/internal/ports"

// Registration is the fixture agent's registry identity, detection rule and
// implemented ports. It deliberately leaves resume, workdir and board out so
// the tagged build also exercises a partially supported agent.
func Registration() ports.AgentRegistration {
	return ports.AgentRegistration{
		ID: AgentID, DisplayName: "Fixture Agent",
		Task: &ports.TaskProcessRule{
			Process: isFixtureProcess, Interactive: isInteractiveFixture, CaseSensitiveNames: true,
		},
		Collection:    Driver{},
		Launch:        Driver{},
		SummarySource: Driver{},
		SummaryRunner: Driver{},
	}
}
