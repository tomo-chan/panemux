package agent

import "cmp"

// Source is where a piece of evidence comes from. The order of the constants
// is the order Reduce trusts them in, most trusted first.
type Source int

// The sources.
const (
	// SourceStateFile is the vendor's own record of the session: Claude
	// Code's ~/.claude/sessions file, codex's thread history and rollout.
	// It decides the state.
	SourceStateFile Source = iota
	// SourceHook is a hook the vendor ran: codex's permission request. It
	// only turns a busy session into one waiting for that request.
	SourceHook
	// SourceProcess is whether the session's process runs. It decides
	// stop, and nothing else.
	SourceProcess
)

// Reading is what a piece of evidence says.
type Reading string

// The readings.
const (
	// ReadingBusy, ReadingWaiting and ReadingIdle are the vendor's own
	// status of the session.
	ReadingBusy    Reading = "busy"
	ReadingWaiting Reading = "waiting"
	ReadingIdle    Reading = "idle"
	// ReadingNoSession is a state file source saying the process has no
	// session yet (codex before its first instruction).
	ReadingNoSession Reading = "no-session"
	// ReadingUnrecognized is a status this build does not know.
	ReadingUnrecognized Reading = "unrecognized"
	// ReadingRunning and ReadingExited are the process source's.
	ReadingRunning Reading = "running"
	ReadingExited  Reading = "exited"
)

// Evidence is one observation of one source. Times are Unix milliseconds on
// the host's own clock, 0 when not known.
type Evidence struct {
	Reading Reading
	// WaitingFor is what a waiting session waits for, as the vendor words it.
	WaitingFor string
	// WaitKind tells two waits that began at the same time apart; see
	// WaitSignature.
	WaitKind string
	Source   Source
	// Observed is when the evidence was read. Of two pieces of one source
	// the later one holds.
	Observed int64
	// Since is when what the evidence reads began.
	Since int64
	// WaitStart is when the wait began, as the vendor recorded it; 0 when
	// it did not.
	WaitStart int64
}

// newer reports whether e replaces old as its source's evidence: it was
// observed later, or, observed at the same time, it is greater field by
// field. The tie-break makes the outcome independent of the order evidence
// arrives in.
func (e Evidence) newer(old Evidence) bool {
	return cmp.Or(
		cmp.Compare(e.Observed, old.Observed),
		cmp.Compare(e.Reading, old.Reading),
		cmp.Compare(e.Since, old.Since),
		cmp.Compare(e.WaitStart, old.WaitStart),
		cmp.Compare(e.WaitKind, old.WaitKind),
		cmp.Compare(e.WaitingFor, old.WaitingFor),
		//mutation:exempt[CONDITIONALS_BOUNDARY] equivalent — at 0 every field is equal, so replacing keeps the same evidence
	) > 0
}
