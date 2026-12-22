package devin

import "panemux/internal/ports"

// Registration is Devin CLI's registry identity, detection rules and
// implemented ports. The registry composes it explicitly; nothing here uses
// init-time side effects.
func Registration() ports.AgentRegistration {
	return ports.AgentRegistration{
		ID: AgentID, DisplayName: "Devin CLI",
		Board: &ports.BoardProcessRule{
			Patterns: []string{AgentID, AgentID + "-*"}, ExcludeTokens: devinHeadless,
			VerifiedWith: "interactive process rules checked 2026-08", AgmsgType: AgentID,
		},
		Task: &ports.TaskProcessRule{
			Process: IsDevinProgram, Interactive: IsInteractiveDevin, VerifiedWith: devinVerified,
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
