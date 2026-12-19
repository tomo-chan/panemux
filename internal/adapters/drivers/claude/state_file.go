package claude

// readState is one state file as read: the fields the dashboard uses, or
// why the file could not be read.
type readState struct {
	name   string
	reason ClaudeStateProblem
	detail string
	st     ClaudeSessionState
}

// readStateFile reads a ~/.claude/sessions file, keeping why it could not
// be read.
func readStateFile(file stateFile) readState {
	st, problem, detail := ParseClaudeSessionState(file.Data)
	return readState{name: file.Name, reason: problem, detail: detail, st: st}
}
