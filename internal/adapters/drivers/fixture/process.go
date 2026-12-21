//go:build panemux_fixture_agent

package fixture

import (
	"path/filepath"
	"strings"
)

// fixtureHeadless is the argument that makes a fixture agent process a
// one-shot run, as the fake CLI's summary mode is, rather than a session.
const fixtureHeadless = "--print"

// isFixtureProcess reports whether command's program is the fixture CLI.
func isFixtureProcess(command, executable string, exactArgv ...[]string) bool {
	program, _, _ := splitFixtureInvocation(command, executable, exactArgv...)
	return program != "" && filepath.Base(program) == AgentID
}

// isInteractiveFixture is a fixture process that is not a one-shot run.
func isInteractiveFixture(command, executable string, exactArgv ...[]string) bool {
	if !isFixtureProcess(command, executable, exactArgv...) {
		return false
	}
	_, args, argsKnown := splitFixtureInvocation(command, executable, exactArgv...)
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

// splitFixtureInvocation separates a process into the program whose
// executable value the host reported and its arguments. It is the fixture
// driver's copy of the registry's invocation boundary: exact argv, when the
// host supplies it, needs no guessing; without it the rendered command must
// begin with the whole executable spelling before its arguments are used.
func splitFixtureInvocation(command, executable string, exactArgv ...[]string) (string, []string, bool) {
	if len(exactArgv) > 0 && len(exactArgv[0]) > 0 && exactArgv[0][0] != "" {
		program := executable
		if program == "" {
			program = exactArgv[0][0]
		}
		return program, exactArgv[0][1:], true
	}
	fields := strings.Fields(strings.TrimLeft(command, " \t"))
	if len(fields) == 0 {
		return "", nil, false
	}
	program, args := fields[0], fields[1:]
	if executable == "" {
		return program, args, true
	}
	program = executable
	if rest, ok := stripExactFixtureProgram(command, executable); ok {
		return program, strings.Fields(rest), true
	}
	return program, nil, false
}

func stripExactFixtureProgram(command, program string) (string, bool) {
	if program == "" || !strings.HasPrefix(command, program) {
		return "", false
	}
	rest := strings.TrimPrefix(command, program)
	return rest, rest == "" || strings.HasPrefix(rest, " ") || strings.HasPrefix(rest, "\t")
}
