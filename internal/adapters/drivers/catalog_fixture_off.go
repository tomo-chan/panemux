//go:build !panemux_fixture_agent

package drivers

import "panemux/internal/ports"

// fixtureRegistrations is empty without the panemux_fixture_agent tag, so no
// shipped binary registers the fixture agent (issue #377).
func fixtureRegistrations() []ports.AgentRegistration { return nil }
