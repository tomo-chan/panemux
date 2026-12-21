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
	VerifiedWith  string
	Patterns      []string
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

// WorkdirState is the part of one agent state file that pane working-directory
// resolution needs. Problem is empty when the file is readable, and otherwise
// one of the StateFileNotJSON, StateFileInvalidPID, or
// StateFileInvalidSessionID values. Mistyped reports whether cwd or sessionId
// was present with a type the parser cannot use.
type WorkdirState struct {
	SessionID string
	CWD       string
	Problem   string
	PID       int
	Mistyped  bool
}

// WorkdirStateParserFunc reads one agent state file for pane working-directory
// resolution. The driver owns the file format; the session package consumes
// only this vendor-neutral result.
type WorkdirStateParserFunc func(data []byte) WorkdirState

// AgentRegistration is everything a driver declares about its agent: the
// registry identity and process rules, and the ports its Driver implements.
// A nil capability port means the agent does not declare that capability.
// Workdir is a declaration only because pane working-directory resolution is
// still owned outside the stage-4 driver composition; WorkdirStateParser is
// an optional part of that resolution for an agent whose resolution reads a
// state file.
type AgentRegistration struct {
	Board              *BoardProcessRule
	Task               *TaskProcessRule
	Collection         CollectionDriver
	Launch             LaunchDriver
	Resume             ResumeDriver
	SummarySource      SummarySource
	SummaryRunner      SummaryRunner
	WorkdirStateParser WorkdirStateParserFunc
	ID                 string
	DisplayName        string
	Aliases            []string
	Workdir            bool
}
