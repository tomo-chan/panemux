package session

import (
	"context"
	"sync/atomic"
	"time"
)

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

// tmuxAttachAttemptObserver counts replay attach attempts at the same seam the
// replay manager uses, independently of how far one attempt gets over SSH.
type tmuxAttachAttemptObserver struct {
	*TmuxSSHSession
	attach   tmuxAttach
	attempts *atomic.Int32
}

// ObserveTmuxSSHAttachAttemptsForTest wraps a tmux attach so an end-to-end test
// can distinguish "no fresh attach was attempted" from "an attempt was made
// but the slow/blocked link did not let it execute".
func ObserveTmuxSSHAttachAttemptsForTest(s *TmuxSSHSession, attempts *atomic.Int32) Session {
	return &tmuxAttachAttemptObserver{TmuxSSHSession: s, attach: s, attempts: attempts}
}

func (s *tmuxAttachAttemptObserver) newAttach(ctx context.Context) (Session, error) {
	s.attempts.Add(1)
	return s.attach.newAttach(ctx)
}

func (s *tmuxAttachAttemptObserver) useAttach(next Session) error {
	return s.attach.useAttach(next)
}

func (s *tmuxAttachAttemptObserver) closeAttach() error {
	return s.attach.closeAttach()
}
