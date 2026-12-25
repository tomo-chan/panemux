package agent

import "slices"

// Reduce decides the session obs is about by folding obs's evidence into
// prev, the agent previously reduced for that session. A zero prev carries no
// evidence, which is what a caller that observes everything at once passes.
// A folding caller passes observations in the order it accepts them; their
// evidence carries that order in Observed and, when known, a causal time in
// Since. Of each source the newest evidence holds (see Evidence.newer), so
// the order the evidence is listed in, evidence listed twice, and the
// contiguous grouping of observations folded one after another with the same
// current answered set do not change the result.
//
// The order of trust:
//
//   - A process that exited makes the session stop, since it exited. A
//     running fact whose process began after that exit supersedes it as
//     process evidence, rather than treating the session as unable to run
//     again; it does not retract the session's other evidence.
//   - Otherwise the state file decides: busy, waiting, idle, no session yet
//     (run) or a status this build does not know (unknown).
//   - A hook only turns a busy session into one waiting for what the hook
//     asks: the state file still says the turn runs while it waits. A
//     hook's wait the operator marked answered (obs.Answered) does not.
//   - State-file evidence whose own state began after a hook's wait began
//     retracts that hook, so a permission request of an earlier turn does not
//     revive in a later one. A state at the same time is not newer: the hook
//     reader already accepts a hook recorded at the turn's start when no turn
//     ID is known, and equality cannot prove the hook stale.
//   - Without a state file the session is unknown.
func Reduce(prev Agent, obs SessionObservation) Agent {
	evidence := append([]Evidence(nil), prev.Evidence...)
	for _, e := range obs.Evidence {
		i := slices.IndexFunc(evidence, func(old Evidence) bool { return old.Source == e.Source })
		switch {
		case i < 0:
			evidence = append(evidence, e)
		case e.newer(evidence[i]):
			evidence[i] = e
		}
	}
	slices.SortFunc(evidence, func(a, b Evidence) int { return int(a.Source) - int(b.Source) })
	evidence = retractHookBeforeStateFile(evidence)
	a := decide(obs.Key, evidence, obs.Answered)
	a.Key, a.Evidence = obs.Key, evidence
	return a
}

// retractHookBeforeStateFile retracts hook evidence a state file has since
// superseded. Since is the evidence's own time here, not the time either file
// happened to be read: rereading an unchanged state file does not make its
// turn newer, and reading an old hook record later does not make its wait
// belong to that turn. A zero time cannot prove the hook stale.
func retractHookBeforeStateFile(evidence []Evidence) []Evidence {
	file := slices.IndexFunc(evidence, func(e Evidence) bool { return e.Source == SourceStateFile })
	hook := slices.IndexFunc(evidence, func(e Evidence) bool { return e.Source == SourceHook })
	if file == -1 || hook == -1 {
		return evidence
	}
	fileSince, hookSince := evidence[file].Since, evidence[hook].Since
	if fileSince == 0 || hookSince == 0 || fileSince <= hookSince {
		return evidence
	}
	return slices.Delete(evidence, hook, hook+1)
}

// SessionObservation is evidence about one session.
type SessionObservation struct {
	// Answered are the waits the operator marked answered ("Input given",
	// issue #384), by wait ID. It is the current set, not a delta: a caller
	// folding observations passes it with every observation. Only a hook's
	// wait is ended this way: a vendor's state file says when its own wait
	// ends, but the record a hook leaves stays after its request was answered.
	Answered map[string]bool
	Key      Key
	Evidence []Evidence
}

func decide(key Key, evidence []Evidence, answered map[string]bool) Agent {
	of := func(s Source) (Evidence, bool) {
		i := slices.IndexFunc(evidence, func(e Evidence) bool { return e.Source == s })
		if i < 0 {
			return Evidence{}, false
		}
		return evidence[i], true
	}
	if proc, ok := of(SourceProcess); ok && proc.Reading == ReadingExited {
		return Agent{State: StateStop, Since: proc.Since}
	}
	file, ok := of(SourceStateFile)
	if !ok {
		return Agent{State: StateUnknown}
	}
	switch file.Reading {
	case ReadingBusy:
		if hook, ok := of(SourceHook); ok && hook.Reading == ReadingWaiting {
			if w := waiting(key, hook); !answered[w.WaitID] {
				return w
			}
		}
		return Agent{State: StateBusy, Since: file.Since}
	case ReadingWaiting:
		return waiting(key, file)
	case ReadingIdle:
		return Agent{State: StateIdle, Since: file.Since}
	case ReadingNoSession:
		return Agent{State: StateRun, Since: file.Since}
	default:
		return Agent{State: StateUnknown, Since: file.Since}
	}
}

func waiting(key Key, e Evidence) Agent {
	return Agent{
		State: StateWait, Since: e.Since, WaitingFor: e.WaitingFor,
		WaitID: WaitSignature(key, e.WaitStart, e.WaitKind),
	}
}
