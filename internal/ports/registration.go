package ports

// ProcessMatch reports whether a host process is, or is an interactive
// session of, the agent a driver integrates. command is the rendered command
// line, executable the host-reported executable value, and exactArgv the
// host-collected argument vector when one is available.
type ProcessMatch func(command, executable string, exactArgv ...[]string) bool

// BoardProcessRule is the process rule Agent Board detects an agent by.
// Unknown arguments are accepted: a newer release's argument must not hide an
// interactive mode the rule already knows.
type BoardProcessRule struct {
	Patterns      []string
	ExcludeTokens []string
	VerifiedWith  string
}

// TaskProcessRule is the process rule task collection and pane session
// matching use.
type TaskProcessRule struct {
	Process            ProcessMatch
	Interactive        ProcessMatch
	CaseSensitiveNames bool
	VerifiedWith       string
}

// AgentRegistration is everything a driver declares about its agent: the
// registry identity and process rules, and the ports its Driver implements.
// A nil capability port means the agent does not declare that capability.
// Workdir is a declaration only because pane working-directory resolution is
// still owned outside the stage-4 driver composition.
type AgentRegistration struct {
	ID            string
	DisplayName   string
	Aliases       []string
	Board         *BoardProcessRule
	Task          *TaskProcessRule
	Workdir       bool
	Collection    CollectionDriver
	Launch        LaunchDriver
	Resume        ResumeDriver
	SummarySource SummarySource
	SummaryRunner SummaryRunner
}
