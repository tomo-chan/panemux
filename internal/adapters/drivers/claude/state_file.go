package claude

import (
	"panemux/internal/ports"
)

// readState is one state file as read: the fields the dashboard uses, or
// why the file could not be read.
type readState struct {
	name   string
	reason ClaudeStateProblem
	detail string
	st     ClaudeSessionState
}

// readStateFile reads a ~/.claude/sessions file with the parser the pane
// header uses too, keeping why it could not be read.
func readStateFile(file StateFile) readState {
	st, problem, detail := ParseClaudeSessionState(file.Data)
	return readState{name: file.Name, reason: problem, detail: detail, st: st}
}

// stateFileProblemReason maps the parser's problem onto the diagnostic
// vocabulary the collection port carries.
func stateFileProblemReason(problem ClaudeStateProblem) string {
	switch problem {
	case ClaudeStateNotJSON:
		return ports.StateFileNotJSON
	case ClaudeStateInvalidPID:
		return ports.StateFileInvalidPID
	case ClaudeStateInvalidSessionID:
		return ports.StateFileInvalidSessionID
	default:
		return string(problem)
	}
}
