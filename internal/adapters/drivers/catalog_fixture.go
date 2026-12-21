//go:build panemux_fixture_agent

package drivers

import (
	"panemux/internal/adapters/drivers/fixture"
	"panemux/internal/ports"
)

// fixtureRegistrations adds the test-only fixture agent after every shipped
// agent in a build that carries its tag (issue #377).
func fixtureRegistrations() []ports.AgentRegistration {
	return []ports.AgentRegistration{fixture.Registration()}
}
