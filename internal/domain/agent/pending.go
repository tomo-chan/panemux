package agent

import (
	"slices"
	"time"
)

// PendingLabelsGrace is how long a new session's labels wait for its tmux
// session to show a session of its vendor before an observation that finds
// none drops them: the first observation after a launch can run before the
// agent has replaced the shell that starts it.
const PendingLabelsGrace = time.Minute

// Placement is where a session runs: TmuxSession is the tmux session it
// runs in, "" outside tmux.
type Placement struct {
	Key         Key
	TmuxSession string
}

// Claim is what becomes of labels a session was started with while its
// vendor had not picked its session ID (issue #264).
type Claim int

// The claims.
const (
	// ClaimWait keeps the labels for a later observation.
	ClaimWait Claim = iota + 1
	// ClaimRecord gives them to the one session found.
	ClaimRecord
	// ClaimAmbiguous drops them: two sessions of the vendor run there, and
	// which one they were meant for cannot be told.
	ClaimAmbiguous
	// ClaimExpired drops them: nothing of the vendor appeared there within
	// PendingLabelsGrace.
	ClaimExpired
)

// ClaimLabels decides the labels held for target — a vendor's session
// started in a tmux session on a host, its session ID unknown — from the
// sessions an observation of that host found, age after they were held:
//
//   - a session of the vendor without an ID there keeps them waiting, even
//     beside one with an ID: which of the two they were meant for is not
//     known yet;
//   - a session of another vendor, in another tmux session, outside tmux or
//     on another host is not the session they were meant for: it neither
//     claims them nor keeps them waiting;
//   - two sessions of the vendor there are ambiguous;
//   - one session of the vendor there gets them (ClaimRecord);
//   - nothing of the vendor there once PendingLabelsGrace has passed drops
//     them.
//
// sessionIDs are the distinct session IDs of the vendor found there,
// whatever the claim: with ClaimRecord the one that gets them, with
// ClaimAmbiguous the ones that make them ambiguous, and with ClaimWait any
// found beside a session without an ID.
func ClaimLabels(target Placement, age time.Duration, sessions []Placement) (claim Claim, sessionIDs []string) {
	var ids []string
	waiting := false
	for _, s := range sessions {
		if s.Key.Host != target.Key.Host || s.Key.Vendor != target.Key.Vendor ||
			s.TmuxSession == "" || s.TmuxSession != target.TmuxSession {

			continue
		}
		switch {
		case s.Key.SessionID == "":
			waiting = true
		case !slices.Contains(ids, s.Key.SessionID):
			ids = append(ids, s.Key.SessionID)
		}
	}
	switch {
	case len(ids) > 1:
		return ClaimAmbiguous, ids
	case waiting:
		return ClaimWait, ids
	case len(ids) == 1:
		return ClaimRecord, ids
	case age >= PendingLabelsGrace:
		return ClaimExpired, nil
	}
	return ClaimWait, nil
}
