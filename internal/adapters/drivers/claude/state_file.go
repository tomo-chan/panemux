package claude

import (
	"panemux/internal/ports"
	"panemux/internal/session"
)

// readState is one state file as read: the fields the dashboard uses, or
// why the file could not be read.
type readState struct {
	name   string
	reason session.ClaudeStateProblem
	detail string
	st     session.ClaudeSessionState
}

// readStateFile reads a ~/.claude/sessions file with the parser the pane
// header uses too, keeping why it could not be read.
func readStateFile(file StateFile) readState {
	st, problem, detail := session.ParseClaudeSessionState(file.Data)
	return readState{name: file.Name, reason: problem, detail: detail, st: st}
}

// stateFileProblemReason maps the parser's problem onto the diagnostic
// vocabulary the collection port carries.
func stateFileProblemReason(problem session.ClaudeStateProblem) string {
	switch problem {
	case session.ClaudeStateNotJSON:
		return ports.StateFileNotJSON
	case session.ClaudeStateInvalidPID:
		return ports.StateFileInvalidPID
	case session.ClaudeStateInvalidSessionID:
		return ports.StateFileInvalidSessionID
	default:
		return string(problem)
	}
}
