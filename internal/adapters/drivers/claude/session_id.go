package claude

import "regexp"

// validClaudeSessionID is the only shape of session ID Claude Code is asked
// about or put in a script for. Letters, digits, "_" and "-" are the shell's
// unquoted word characters, so a validated ID cannot expand, escape its
// quotes or inject a command.
var validClaudeSessionID = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
