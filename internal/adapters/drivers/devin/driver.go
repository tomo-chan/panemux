// Package devin adapts Devin CLI's session database and locks, process
// shape, launch commands and summarizing CLI to panemux's agent ports.
package devin

import "panemux/internal/ports"

// Driver is Devin CLI's implementation of the agent capability ports. It is
// stateless: every value it needs is passed to the method that uses it.
type Driver struct{}

var (
	_ ports.AgentDriver      = Driver{}
	_ ports.CollectionDriver = Driver{}
	_ ports.LaunchDriver     = Driver{}
	_ ports.ResumeDriver     = Driver{}
	_ ports.SummarySource    = Driver{}
	_ ports.SummaryRunner    = Driver{}
)
