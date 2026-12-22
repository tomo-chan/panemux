package ports

// AgentDriver is the complete driver contract for one coding agent. The
// capability interfaces remain useful on their own because the application
// composes collection, launch, resume and summary separately; a driver that
// implements every capability implements AgentDriver without any extra
// method.
type AgentDriver interface {
	CollectionDriver
	LaunchDriver
	ResumeDriver
	SummarySource
	SummaryRunner
	WorkdirResolver
}
