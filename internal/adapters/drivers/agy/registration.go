// Package agy adapts Antigravity CLI's process shape, Agent Board identity,
// launch and resume commands, and pane working-directory resolution to
// panemux's agent ports.
package agy

import "panemux/internal/ports"

// Registration is Antigravity CLI's registry identity, detection rules and
// implemented ports. Collection and summary arrive with their own
// registrations.
func Registration() ports.AgentRegistration {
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
		Launch: Driver{}, Resume: Driver{},
		Workdir: true, WorkdirResolver: Driver{},
	}
}
