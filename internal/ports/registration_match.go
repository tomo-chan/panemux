package ports

import (
	"path/filepath"
	"strings"
)

// MatchBoard returns the first registration whose Board rule matches command.
// As in the agent registry, the first registration whose program matches
// decides: an exclude token makes the process no agent's rather than a later
// agent's whose patterns overlap.
func MatchBoard(registrations []AgentRegistration, command string) (AgentRegistration, bool) {
	for _, registration := range registrations {
		rule := registration.Board
		if rule == nil || !boardProgramMatches(rule, command) {
			continue
		}
		if boardHasExclude(rule, command) {
			return AgentRegistration{}, false
		}
		return registration, true
	}
	return AgentRegistration{}, false
}

func boardProgramMatches(rule *BoardProcessRule, command string) bool {
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return false
	}
	binary := strings.ToLower(filepath.Base(fields[0]))
	for _, pattern := range rule.Patterns {
		if prefix, ok := strings.CutSuffix(pattern, "*"); ok {
			if strings.HasPrefix(binary, prefix) {
				return true
			}
		} else if binary == pattern {
			return true
		}
	}
	return false
}

func boardHasExclude(rule *BoardProcessRule, command string) bool {
	for _, arg := range strings.Fields(command)[1:] {
		for _, token := range rule.ExcludeTokens {
			if arg == token {
				return true
			}
		}
	}
	return false
}

// MatchTask returns the first registration whose task process rule matches.
// When that registration does not consider the process interactive, no later
// overlapping registration may claim it.
func MatchTask(
	registrations []AgentRegistration, command, executable string, exactArgv ...[]string,
) (AgentRegistration, bool) {
	for _, registration := range registrations {
		rule := registration.Task
		if rule == nil || !rule.Process(command, executable, exactArgv...) {
			continue
		}
		if rule.Interactive != nil && !rule.Interactive(command, executable, exactArgv...) {
			return AgentRegistration{}, false
		}
		return registration, true
	}
	return AgentRegistration{}, false
}
