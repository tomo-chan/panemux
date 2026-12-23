// Package agy adapts Antigravity CLI's process shape and Agent Board identity
// to panemux's agent ports.
package agy

import "panemux/internal/ports"

// Registration is Antigravity CLI's registry identity, detection rules and
// implemented ports. This driver declares detect and board only; collection,
// launch, resume, workdir and summary arrive with their own registrations.
func Registration() ports.AgentRegistration {
	return ports.AgentRegistration{
		ID: AgentID, DisplayName: "Antigravity CLI",
		Board: &ports.BoardProcessRule{
			Patterns: []string{AgentID, AgentID + "-*"}, ExcludeTokens: agyBoardExcludes,
			VerifiedWith: agyVerified, AgmsgType: "antigravity",
		},
		Task: &ports.TaskProcessRule{
			Process: IsAgyProgram, Interactive: IsInteractiveAgy,
			CaseSensitiveNames: true, VerifiedWith: agyVerified,
		},
	}
}
