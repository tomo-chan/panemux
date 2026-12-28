package ports

// ProcessMatch reports whether a host process is, or is an interactive
// session of, the agent a driver integrates. command is the rendered command
// line, executable the host-reported executable value, and exactArgv the
// host-collected argument vector when one is available.
type ProcessMatch func(command, executable string, exactArgv ...[]string) bool

// BoardProcessRule is the process rule that identifies an agent in the shared
// host observation's Board evidence. Unknown arguments are accepted: a newer
// release's argument must not hide an interactive mode the rule already knows.
type BoardProcessRule struct {
	VerifiedWith string
	Patterns     []string
	// Interactive, when non-nil, is the driver-owned interactive-session
	// judgment used after Patterns identify the program; ExcludeTokens then do
	// not participate. A nil Interactive keeps the legacy token rule.
	Interactive   ProcessMatch
	ExcludeTokens []string
}

// TaskProcessRule is the process rule task collection and pane session
// matching use.
type TaskProcessRule struct {
	Process            ProcessMatch
	Interactive        ProcessMatch
	VerifiedWith       string
	CaseSensitiveNames bool
}

// AgentRegistration is everything a driver declares about its agent: the
// registry identity and process rules, and the ports its Driver implements.
// A nil capability port means the agent does not declare that capability.
// Workdir remains an explicit declaration beside WorkdirResolver so a driver
// must state the capability and supply its resolver consistently; the
// registry rejects a registration where the two disagree.
type AgentRegistration struct {
	Board           *BoardProcessRule
	Task            *TaskProcessRule
	Collection      CollectionDriver
	Launch          LaunchDriver
	Resume          ResumeDriver
	SummarySource   SummarySource
	SummaryRunner   SummaryRunner
	WorkdirResolver WorkdirResolver
	ID              string
	DisplayName     string
	Aliases         []string
	Workdir         bool
	// DefaultSummary marks the agent the legacy unqualified summary request uses.
	// Composition sets it on at most one registration.
	DefaultSummary bool
}
