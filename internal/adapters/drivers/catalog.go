// Package drivers composes the coding-agent drivers panemux ships. The
// registry consumes these registrations through internal/ports; it does not
// import or enumerate the vendor packages itself.
package drivers

import (
	"panemux/internal/adapters/drivers/agy"
	"panemux/internal/adapters/drivers/claude"
	"panemux/internal/adapters/drivers/codex"
	"panemux/internal/adapters/drivers/devin"
	"panemux/internal/ports"
)

const boardDetectionVerified = "interactive process rules checked 2026-08"

// Registrations are every registered agent in matching order: the first
// Board rule that matches a process names its type. The fixture agents a
// tagged build adds follow every shipped agent.
func Registrations() []ports.AgentRegistration {
	return append(shippedRegistrations(), fixtureRegistrations()...)
}

// shippedRegistrations composes the shipped agents explicitly. Explicit
// composition keeps registration order and the fixture build tag visible at
// the composition point; init-time self-registration would hide both in the
// program's import graph.
func shippedRegistrations() []ports.AgentRegistration {
	claudeRegistration := claude.Registration()
	// The legacy unqualified summary endpoint predates the other summary
	// adapters; registration order is agent matching and display order, so the
	// endpoint's agent is an explicit composition fact instead.
	claudeRegistration.DefaultSummary = true
	return []ports.AgentRegistration{
		agy.Registration(),
		claudeRegistration,
		codex.Registration(),
		boardOnly("cursor", "Cursor", "cursor", "cursor-agent", "cursor-agent-*"),
		devin.Registration(),
		boardOnly("gemini", "Gemini CLI", "gemini", "gemini", "gemini-*"),
		boardOnly("grok-build", "Grok Build", "grok-build", "grok", "grok-*"),
		boardOnly("opencode", "opencode", "opencode", "opencode", "opencode-*"),
	}
}

// boardOnly is an agent Agent Board detects and no driver implements.
func boardOnly(id, displayName, agmsgType string, patterns ...string) ports.AgentRegistration {
	return ports.AgentRegistration{
		ID: id, DisplayName: displayName,
		Board: &ports.BoardProcessRule{
			Patterns: patterns, VerifiedWith: boardDetectionVerified, AgmsgType: agmsgType,
		},
	}
}
