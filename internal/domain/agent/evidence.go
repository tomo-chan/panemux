package agent

import "cmp"

// Source is where a piece of evidence comes from. The constants are listed in
// the order Reduce consults them: an exited process first, then the state
// file, then the hook (see Reduce). The zero value is no source.
type Source int

// The sources.
const (
	// SourceProcess is whether the session's process runs. It decides
	// stop, and nothing else.
	SourceProcess Source = iota + 1
	// SourceStateFile is the vendor's own record of the session: Claude
	// Code's ~/.claude/sessions file, codex's thread history and rollout.
	// It decides the state while the process runs.
	SourceStateFile
	// SourceHook is a hook the vendor ran: codex's permission request. It
	// only turns a busy session into one waiting for that request.
	SourceHook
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

// Evidence is one observation of one source. Since and WaitStart are Unix
// milliseconds on the host's own clock, 0 when not known. Observed uses the
// same units, but is the observer's ordering token rather than a display
// timestamp.
type Evidence struct {
	Reading Reading
	// WaitingFor is what a waiting session waits for, as the vendor words it.
	WaitingFor string
	// WaitKind tells two waits that began at the same time apart; see
	// WaitSignature.
	WaitKind string
	Source   Source
	// Observed is when the evidence was read. A caller folding change
	// notifications assigns it in observation order, even when several reads
	// share one clock millisecond. Of two pieces of one source the later one
	// holds; it does not order evidence across sources.
	Observed int64
	// Since is when what the evidence reads began. For process evidence it
	// is when the process started running or exited; a folding caller uses it
	// to order an exit and a resume without relying on the host clock at the
	// time they were read.
	Since int64
	// WaitStart is when the wait began, as the vendor recorded it; 0 when
	// it did not.
	WaitStart int64
}

// newer reports whether e replaces old as its source's evidence. Process
// evidence is ordered first by the time its running or exited state began
// (Since), so a process started after an exit is not hidden by an equal or
// backward read time. A process fact without that time is older than one
// that carries it; observation order breaks the tie. Other evidence is
// ordered by when it was observed. At one time an exit wins (a process seen
// both running and exited then has exited); after that the greater field
// wins. The tie-break makes the outcome independent of the order evidence
// arrives in.
func (e Evidence) newer(old Evidence) bool {
	return cmp.Or(
		cmp.Compare(e.order(), old.order()),
		cmp.Compare(e.Observed, old.Observed),
		cmp.Compare(exit(e), exit(old)),
		cmp.Compare(e.Reading, old.Reading),
		cmp.Compare(e.Since, old.Since),
		cmp.Compare(e.WaitStart, old.WaitStart),
		cmp.Compare(e.WaitKind, old.WaitKind),
		cmp.Compare(e.WaitingFor, old.WaitingFor),
		//mutation:exempt[CONDITIONALS_BOUNDARY] equivalent — at 0 every field is equal, so replacing keeps the same evidence
	) > 0
}

// order is the ordering time of e's fact. Process evidence carries the time
// its state began in Since; other evidence is ordered by its observation.
func (e Evidence) order() int64 {
	if e.Source == SourceProcess {
		return e.Since
	}
	return e.Observed
}

func exit(e Evidence) int {
	if e.Reading == ReadingExited {
		return 1
	}
	return 0
}
