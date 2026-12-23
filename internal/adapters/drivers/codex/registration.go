package codex

import "panemux/internal/ports"

// Registration is Codex's registry identity, detection rules and implemented
// ports. The registry composes it explicitly; nothing here uses init-time
// side effects.
func Registration() ports.AgentRegistration {
	return ports.AgentRegistration{
		ID: AgentID, DisplayName: "Codex",
		Board: &ports.BoardProcessRule{
			Patterns: []string{AgentID, AgentID + "-*"}, ExcludeTokens: codexHeadless,
			VerifiedWith: "interactive process rules checked 2026-08", AgmsgType: AgentID,
		},
		Task: &ports.TaskProcessRule{
			Process: IsCodexProgram, Interactive: IsInteractiveCodex,
			CaseSensitiveNames: true, VerifiedWith: codexVerified,
		},
		Workdir:         true,
		WorkdirResolver: Driver{},
		Collection:      Driver{},
		Launch:          Driver{},
		Resume:          Driver{},
		SummarySource:   Driver{},
		SummaryRunner:   Driver{},
	}
}
