package session

// Exposed to the session_test package, whose end-to-end tests drive the
// WebSocket handler (which imports this package) over the real-tmux harness.
var (
	RealTmuxSSHClientWithLatency = realTmuxSSHClientWithLatency
	NewTmuxSSHAttachFromClient   = newTmuxSSHAttachFromClient
	ReplayTmuxCommand            = replayTmuxCommand
	SkipRealTmuxInShort          = skipRealTmuxInShort
)
