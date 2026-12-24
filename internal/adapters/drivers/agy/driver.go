package agy

import "panemux/internal/ports"

// Driver is Antigravity CLI's implementation of the agent capability ports.
// It is stateless: every value it needs is passed to the method that uses it.
type Driver struct{}

var (
	_ ports.CollectionDriver = Driver{}
	_ ports.LaunchDriver     = Driver{}
	_ ports.ResumeDriver     = Driver{}
	_ ports.WorkdirResolver  = Driver{}
	_ ports.SummarySource    = Driver{}
	_ ports.SummaryRunner    = Driver{}
)
