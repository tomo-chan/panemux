// Package agy adapts Antigravity CLI's process shape, Agent Board identity,
// collection, launch and resume commands, and pane working-directory resolution to
// panemux's agent ports.
package agy

import "panemux/internal/ports"

// Registration is Antigravity CLI's registry identity, detection rules and
// implemented ports, including task summaries.
func Registration() ports.AgentRegistration {
	collection := newCollectionDriver()
	return ports.AgentRegistration{
		ID: AgentID, DisplayName: "Antigravity CLI",
		Board: &ports.BoardProcessRule{
			Patterns: []string{AgentID, AgentID + "-*"}, Interactive: IsInteractiveAgy,
			VerifiedWith: agyVerified, AgmsgType: "antigravity",
		},
		Task: &ports.TaskProcessRule{
			Process: IsAgyProgram, Interactive: IsInteractiveAgy,
			CaseSensitiveNames: true, VerifiedWith: agyVerified,
		},
		Collection: collection, Launch: Driver{}, Resume: Driver{},
		Workdir: true, WorkdirResolver: Driver{},
		SummarySource: Driver{}, SummaryRunner: Driver{},
	}
}
