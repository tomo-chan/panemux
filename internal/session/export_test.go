package session

import "time"

// Exposed to the session_test package, whose end-to-end tests drive the
// WebSocket handler (which imports this package) over the real-tmux harness.
var (
	RealTmuxSSHClientWithLatency = realTmuxSSHClientWithLatency
	NewTmuxSSHAttachFromClient   = newTmuxSSHAttachFromClient
	ReplayTmuxCommand            = replayTmuxCommand
	SkipRealTmuxInShort          = skipRealTmuxInShort
	TmuxReplayTimeoutForTest     = func() time.Duration { return tmuxReplayTimeout }
	SetTmuxReplayNowForTest      = func(now func() time.Time) func() {
		previous := tmuxReplayNow
		tmuxReplayNow = now
		return func() { tmuxReplayNow = previous }
	}
)
