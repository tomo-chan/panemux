//go:build panemux_fixture_agent

package fixture

import (
	"path/filepath"

	"panemux/internal/ports"
)

// fixtureHeadless is the argument that makes a fixture agent process a
// one-shot run, as the fake CLI's summary mode is, rather than a session.
const fixtureHeadless = "--print"

// isFixtureProcess reports whether command's program is the fixture CLI.
func isFixtureProcess(command, executable string, exactArgv ...[]string) bool {
	program, _, _ := ports.SplitInvocation(command, executable, exactArgv...)
	return program != "" && filepath.Base(program) == AgentID
}

// isInteractiveFixture is a fixture process that is not a one-shot run.
func isInteractiveFixture(command, executable string, exactArgv ...[]string) bool {
	if !isFixtureProcess(command, executable, exactArgv...) {
		return false
	}
	_, args, argsKnown := ports.SplitInvocation(command, executable, exactArgv...)
	if !argsKnown {
		return false
	}
	for _, arg := range args {
		if arg == fixtureHeadless {
			return false
		}
	}
	return true
}
