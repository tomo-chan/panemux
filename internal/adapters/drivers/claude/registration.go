package claude

import "panemux/internal/ports"

// Registration is Claude Code's registry identity, detection rules and
// implemented ports. The registry composes it explicitly; nothing here uses
// init-time side effects.
func Registration() ports.AgentRegistration {
	return ports.AgentRegistration{
		ID: AgentID, DisplayName: "Claude Code", Aliases: claudeAliases,
		Board: &ports.BoardProcessRule{
			Patterns: []string{AgentID, claudeCodeName, AgentID + "-*"}, ExcludeTokens: claudeHeadless,
			VerifiedWith: "interactive process rules checked 2026-08",
		},
		Task: &ports.TaskProcessRule{
			Process: IsClaudeProcess, Interactive: IsInteractiveClaude, CaseSensitiveNames: true,
		},
		Workdir:            true,
		WorkdirStateParser: parseWorkdirState,
		Collection:         Driver{},
		Launch:             Driver{},
		Resume:             Driver{},
		SummarySource:      Driver{},
		SummaryRunner:      Driver{},
	}
}
