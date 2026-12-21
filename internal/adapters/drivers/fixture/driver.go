//go:build panemux_fixture_agent

package fixture

import "panemux/internal/ports"

// Driver is the fixture agent's implementation of the capability ports it
// supports. It is stateless: every value it needs is passed to the method
// that uses it. The fixture agent deliberately has no resume capability.
type Driver struct{}

var (
	_ ports.CollectionDriver = Driver{}
	_ ports.LaunchDriver     = Driver{}
	_ ports.SummarySource    = Driver{}
	_ ports.SummaryRunner    = Driver{}
)
